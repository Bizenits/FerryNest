// Package engine runs and supervises the bundled Syncthing binary as a
// private child process that only FerryNest talks to.
package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/i18n"
	"github.com/Bizenits/FerryNest/internal/stclient"
)

type Engine struct {
	Binary string
	Home   string
	APIKey string
	// ListenPort is used for the private listen addresses written before
	// the first start (see PrivatizeConfig).
	ListenPort int

	mu       sync.Mutex
	cmd      *exec.Cmd
	client   *stclient.Client
	running  bool
	lastErr  string
	logs     []string
	stopping bool
	// Started is signalled (non-blocking) every time the engine becomes ready.
	Started chan struct{}
	done    chan struct{}
	wake    chan struct{}
}

// Done is closed when Run has returned and the engine process is gone.
func (e *Engine) Done() <-chan struct{} { return e.done }

// Retry restarts a failed engine right away instead of waiting for the
// backoff (after the user repaired something).
func (e *Engine) Retry() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func New(binary, home, apiKey string) *Engine {
	return &Engine{Binary: binary, Home: home, APIKey: apiKey, Started: make(chan struct{}, 1), done: make(chan struct{}), wake: make(chan struct{}, 1)}
}

// FindBinary locates the Syncthing executable shipped with FerryNest.
func FindBinary() (string, error) {
	name := "syncthing"
	if runtime.GOOS == "windows" {
		name = "syncthing.exe"
	}
	var cands []string
	if v := os.Getenv("FERRYNEST_ENGINE"); v != "" {
		cands = append(cands, v)
	}
	if exe, err := os.Executable(); err == nil {
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		dir := filepath.Dir(exe)
		cands = append(cands,
			filepath.Join(dir, name),
			filepath.Join(dir, "engine", name),
			filepath.Join(dir, "..", "Resources", name), // macOS .app bundle
			filepath.Join(dir, "..", "lib", "ferrynest", name),
		)
	}
	cands = append(cands, filepath.Join("build", "engine", name))
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return filepath.Abs(c)
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", errors.New(i18n.T(i18n.App(), "未找到同步引擎（syncthing），请重新安装 FerryNest"))
}

func (e *Engine) Client() *stclient.Client {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.client
}

func (e *Engine) Running() (bool, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running, e.lastErr
}

func (e *Engine) Logs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.logs...)
}

func (e *Engine) appendLog(l string) {
	e.mu.Lock()
	e.logs = append(e.logs, l)
	if len(e.logs) > 500 {
		e.logs = e.logs[len(e.logs)-500:]
	}
	e.mu.Unlock()
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// ensureIdentity creates certificate and base config on first run.
func (e *Engine) ensureIdentity(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(e.Home, "cert.pem")); err == nil {
		return nil
	}
	if err := os.MkdirAll(e.Home, 0o700); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, e.Binary, "generate", "--home="+e.Home, "--no-port-probing")
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return errors.New(i18n.Tf(i18n.App(), "初始化引擎失败：%v：%s", err, strings.TrimSpace(string(out))))
	}
	return nil
}

// Run starts the engine and restarts it if it dies, until ctx is cancelled.
func (e *Engine) Run(ctx context.Context) {
	defer close(e.done)
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := e.runOnce(ctx)
		e.mu.Lock()
		e.running = false
		if err != nil && ctx.Err() == nil {
			e.lastErr = err.Error()
			log.Printf("engine stopped after %s: %v", time.Since(start).Round(time.Second), err)
		}
		e.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		case <-e.wake:
			backoff = time.Second
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (e *Engine) runOnce(ctx context.Context) error {
	if err := e.ensureIdentity(ctx); err != nil {
		return err
	}
	// Never let the engine reach Syncthing's public servers on its own.
	if err := PrivatizeConfig(filepath.Join(e.Home, "config.xml"), e.ListenPort); err != nil {
		return errors.New(i18n.Tf(i18n.App(), "初始化引擎失败：%v：%s", err, "config.xml"))
	}
	port, err := freePort()
	if err != nil {
		return err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	cmd := exec.Command(e.Binary, e.serveArgs(addr)...)
	cmd.Env = append(os.Environ(), serveEnv()...)
	hideWindow(cmd)
	stdout, _ := cmd.StdoutPipe()
	cmd.Stderr = cmd.Stdout
	pidFile := filepath.Join(e.Home, "ferrynest-engine.pid")
	killStale(pidFile)
	if err := cmd.Start(); err != nil {
		return errors.New(i18n.Tf(i18n.App(), "启动引擎失败：%v", err))
	}
	_ = os.WriteFile(pidFile, []byte(fmt.Sprint(cmd.Process.Pid)), 0o600)
	defer os.Remove(pidFile)
	go e.pump(stdout)
	client := stclient.New("http://"+addr, e.APIKey)
	e.mu.Lock()
	e.cmd = cmd
	e.client = client
	e.mu.Unlock()

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	// wait for REST API
	ready := false
	for i := 0; i < 150 && !ready; i++ {
		select {
		case err := <-done:
			return errors.New(i18n.Tf(i18n.App(), "引擎意外退出：%v", err))
		case <-time.After(200 * time.Millisecond):
		}
		hctx, cancel := context.WithTimeout(ctx, time.Second)
		if client.Health(hctx) == nil {
			ready = true
		}
		cancel()
	}
	if !ready {
		_ = cmd.Process.Kill()
		return errors.New(i18n.T(i18n.App(), "引擎启动超时"))
	}
	e.mu.Lock()
	e.running, e.lastErr = true, ""
	e.mu.Unlock()
	select {
	case e.Started <- struct{}{}:
	default:
	}

	select {
	case err := <-done:
		return errors.New(i18n.Tf(i18n.App(), "引擎退出：%v", err))
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = client.Shutdown(sctx)
		cancel()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		return nil
	}
}

// killStale stops an engine left behind by a previous crashed FerryNest
// process; two engines must never share the same database.
func killStale(pidFile string) {
	b, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	var pid int
	if _, err := fmt.Sscan(string(b), &pid); err != nil || pid <= 0 {
		return
	}
	if !isEngineProcess(pid) {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
		time.Sleep(500 * time.Millisecond)
	}
}

func (e *Engine) pump(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		e.appendLog(sc.Text())
		if os.Getenv("FERRYNEST_ENGINE_LOG") != "" {
			fmt.Fprintln(os.Stderr, "[engine]", sc.Text())
		}
	}
}
