package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Abbreviated output of `syncthing generate` (v2): every networking default
// points at Syncthing's public servers.
const generated = `<configuration version="51">
    <device id="AAAA" name="pc" compression="metadata">
        <address>dynamic</address>
    </device>
    <gui enabled="true" tls="false">
        <address>127.0.0.1:8384</address>
    </gui>
    <options>
        <listenAddress>default</listenAddress>
        <globalAnnounceServer>default</globalAnnounceServer>
        <globalAnnounceEnabled>true</globalAnnounceEnabled>
        <localAnnounceEnabled>true</localAnnounceEnabled>
        <relaysEnabled>true</relaysEnabled>
        <startBrowser>true</startBrowser>
        <natEnabled>true</natEnabled>
        <urAccepted>0</urAccepted>
        <urSeen>0</urSeen>
        <urURL>https://data.syncthing.net/newdata</urURL>
        <autoUpgradeIntervalH>12</autoUpgradeIntervalH>
        <stunKeepaliveStartS>180</stunKeepaliveStartS>
        <stunServer>default</stunServer>
        <crashReportingEnabled>true</crashReportingEnabled>
    </options>
    <defaults></defaults>
</configuration>
`

func el(tag, v string) string { return "<" + tag + ">" + v + "</" + tag + ">" }

func TestPrivatizeFreshConfig(t *testing.T) {
	out, err := privatize([]byte(generated), 22001)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, bad := range []string{el("listenAddress", "default"), el("globalAnnounceServer", "default"), el("stunServer", "default"),
		"relays.syncthing.net", el("urAccepted", "0"), el("crashReportingEnabled", "true"), el("autoUpgradeIntervalH", "12"),
		el("relaysEnabled", "true"), el("globalAnnounceEnabled", "true"), el("startBrowser", "true"), el("stunKeepaliveStartS", "180")} {
		if strings.Contains(s, bad) {
			t.Errorf("still contains %s", bad)
		}
	}
	for _, want := range []string{el("listenAddress", "tcp://0.0.0.0:22001"), el("listenAddress", "quic://0.0.0.0:22001"),
		el("urAccepted", "-1"), el("crashReportingEnabled", "false"), el("autoUpgradeIntervalH", "0"),
		el("relaysEnabled", "false"), el("globalAnnounceEnabled", "false"), el("stunKeepaliveStartS", "0"),
		el("localAnnounceEnabled", "true"), "<address>dynamic</address>", "<defaults></defaults>"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in\n%s", want, s)
		}
	}
	// idempotent
	again, _ := privatize(out, 22001)
	if string(again) != s {
		t.Fatalf("not idempotent:\n%s\n---\n%s", s, again)
	}
}

func TestPrivatizeKeepsPrivateServers(t *testing.T) {
	conf := strings.Replace(generated, "<listenAddress>default</listenAddress>",
		"<listenAddress>tcp://0.0.0.0:22000</listenAddress>\n        <listenAddress>relay://hub.example:22067/?id=X&amp;token=t</listenAddress>\n        <listenAddress>dynamic+https://relays.syncthing.net/endpoint</listenAddress>", 1)
	conf = strings.Replace(conf, "<globalAnnounceServer>default</globalAnnounceServer>",
		"<globalAnnounceServer>https://hub.example:8443/?id=Y</globalAnnounceServer>\n        <globalAnnounceServer>https://discovery-v4.syncthing.net/v2/</globalAnnounceServer>", 1)
	conf = strings.Replace(conf, "<stunServer>default</stunServer>", "<stunServer>hub.example:3478</stunServer>", 1)
	out, err := privatize([]byte(conf), 22000)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"relay://hub.example:22067/?id=X&amp;token=t", "https://hub.example:8443/?id=Y", "hub.example:3478",
		el("relaysEnabled", "true"), el("globalAnnounceEnabled", "true"), el("stunKeepaliveStartS", "180"), el("listenAddress", "tcp://0.0.0.0:22000")} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in\n%s", want, s)
		}
	}
	if strings.Contains(s, "relays.syncthing.net") || strings.Contains(s, "discovery-v4") || strings.Contains(s, "quic://") {
		t.Errorf("public server kept or private listen list changed:\n%s", s)
	}
}

func TestPrivatizeFileAndFlags(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.xml")
	if err := PrivatizeConfig(p, 0); err != nil {
		t.Fatalf("missing file must be ignored: %v", err)
	}
	if err := os.WriteFile(p, []byte(generated), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PrivatizeConfig(p, 0); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "tcp://0.0.0.0:22000") || strings.Contains(string(b), ">default<") {
		t.Fatalf("file not privatized:\n%s", b)
	}
	if _, err := privatize([]byte("<configuration/>"), 0); err == nil {
		t.Fatal("config without options must be rejected")
	}
	e := New("syncthing", dir, "key")
	args := strings.Join(e.serveArgs("127.0.0.1:1"), " ")
	for _, f := range []string{"--no-upgrade", "--no-restart", "--no-browser", "--gui-address=http://127.0.0.1:1"} {
		if !strings.Contains(args, f) {
			t.Errorf("serve flags lack %s: %s", f, args)
		}
	}
	if env := strings.Join(serveEnv(), " "); !strings.Contains(env, "STNOUPGRADE=1") || !strings.Contains(env, "STNODEFAULTFOLDER=1") {
		t.Errorf("env: %s", env)
	}
}
