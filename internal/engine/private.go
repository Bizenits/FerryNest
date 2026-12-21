package engine

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Before every start the engine's config.xml is rewritten so that the
// managed Syncthing never talks to Syncthing's public infrastructure on its
// own: no global discovery, public relays or STUN servers, no upgrade
// checks, no usage reports and no crash reports. This matters most on the
// very first start, right after `syncthing generate`, whose defaults would
// otherwise reach out to relays.syncthing.net and discovery.syncthing.net
// before FerryNest gets a chance to apply its network options over the
// REST API.
//
// Private hub relays/discovery servers already in the file are kept, so
// paired computers keep finding each other while the hub is unreachable.
// When the user's server explicitly allows public infrastructure, the
// reconcile loop turns it back on after start (it always re-applies the
// network options when the engine (re)starts).

// publicHost matches addresses that belong to Syncthing's public servers.
var publicHost = regexp.MustCompile(`(?i)(^default$|syncthing\.net)`)

// Values that must hold whatever the user's server allows.
var alwaysPrivate = [][2]string{
	{"urAccepted", "-1"}, // usage reporting declined
	{"crashReportingEnabled", "false"},
	{"autoUpgradeIntervalH", "0"}, // never check for upgrades
	{"startBrowser", "false"},
}

// PrivatizeConfig applies privatize to the config file at path, if it exists.
func PrivatizeConfig(path string, listenPort int) error {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	out, err := privatize(b, listenPort)
	if err != nil {
		return err
	}
	if string(out) == string(b) {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

var optionsRe = regexp.MustCompile(`(?s)<options>(.*?)</options>`)

// privatize rewrites the <options> section of a Syncthing config.xml.
func privatize(conf []byte, listenPort int) ([]byte, error) {
	loc := optionsRe.FindSubmatchIndex(conf)
	if loc == nil {
		return nil, fmt.Errorf("config.xml has no <options> section")
	}
	if listenPort <= 0 {
		listenPort = 22000
	}
	opts := string(conf[loc[2]:loc[3]])

	// list elements: drop public entries
	var listen, disco, stun []string
	opts, listen = dropList(opts, "listenAddress")
	opts, disco = dropList(opts, "globalAnnounceServer")
	opts, stun = dropList(opts, "stunServer")
	if len(listen) == 0 {
		listen = []string{fmt.Sprintf("tcp://0.0.0.0:%d", listenPort), fmt.Sprintf("quic://0.0.0.0:%d", listenPort)}
	}
	relays := false
	for _, l := range listen {
		if strings.HasPrefix(l, "relay://") || strings.HasPrefix(l, "dynamic+") {
			relays = true
		}
	}
	var add strings.Builder
	for _, l := range listen {
		add.WriteString("\n        <listenAddress>" + l + "</listenAddress>")
	}
	for _, d := range disco {
		add.WriteString("\n        <globalAnnounceServer>" + d + "</globalAnnounceServer>")
	}
	for _, s := range stun {
		add.WriteString("\n        <stunServer>" + s + "</stunServer>")
	}
	opts = add.String() + opts

	set := append([][2]string(nil), alwaysPrivate...)
	if len(disco) == 0 {
		// an empty list reads back as "default", so switch announcing off
		set = append(set, [2]string{"globalAnnounceEnabled", "false"})
	}
	if !relays {
		set = append(set, [2]string{"relaysEnabled", "false"})
	}
	if len(stun) == 0 {
		// likewise for STUN: a zero start interval disables it entirely
		set = append(set, [2]string{"stunKeepaliveStartS", "0"})
	}
	for _, kv := range set {
		opts = setScalar(opts, kv[0], kv[1])
	}
	out := make([]byte, 0, len(conf)+256)
	out = append(out, conf[:loc[2]]...)
	out = append(out, opts...)
	out = append(out, conf[loc[3]:]...)
	return out, nil
}

// dropList removes every <tag>…</tag> line from opts and returns the values
// that do not point at public servers.
func dropList(opts, tag string) (string, []string) {
	re := regexp.MustCompile(`[ \t]*<` + tag + `>([^<]*)</` + tag + `>\r?\n?`)
	var keep []string
	opts = re.ReplaceAllStringFunc(opts, func(m string) string {
		v := strings.TrimSpace(re.FindStringSubmatch(m)[1])
		if v != "" && !publicHost.MatchString(v) {
			keep = append(keep, v)
		}
		return ""
	})
	return opts, keep
}

// setScalar sets <tag>value</tag>, adding the element if it is missing.
func setScalar(opts, tag, value string) string {
	re := regexp.MustCompile(`<` + tag + `>[^<]*</` + tag + `>`)
	el := "<" + tag + ">" + value + "</" + tag + ">"
	if re.MatchString(opts) {
		return re.ReplaceAllString(opts, el)
	}
	return strings.TrimRight(opts, " \t\r\n") + "\n        " + el + "\n    "
}

// serveArgs are the command line flags of `syncthing serve`.
func (e *Engine) serveArgs(addr string) []string {
	return []string{"serve",
		"--home=" + e.Home, "--no-browser", "--no-restart", "--no-upgrade",
		"--gui-address=http://" + addr, "--gui-apikey=" + e.APIKey, "--log-max-old-files=2"}
}

// serveEnv is added to the engine's environment: no default folder, no
// upgrade checks.
func serveEnv() []string { return []string{"STNODEFAULTFOLDER=1", "STNOUPGRADE=1"} }
