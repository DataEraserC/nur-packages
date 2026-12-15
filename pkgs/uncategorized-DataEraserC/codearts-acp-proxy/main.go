// codearts-acp-proxy is a stdio ACP proxy in front of `codearts acp` that
// fixes two gaps in the CodeArts kernel's ACP surface:
//
//   - The kernel reads its bash mode, permission rules, sandbox network policy
//     and sandbox filesystem whitelist from the account-wide data directory
//     ($KERNEL_DATA_DIR). Every ACP process on the account therefore shares
//     them, so a WebMux chat cannot keep its own security settings. The proxy
//     starts each kernel on a private data directory whose permission/ and
//     sandbox/ storage are private copies and whose session database, login
//     state and session artifacts are links to the shared account directory.
//   - The kernel advertises only `model` and `mode` as ACP config options, so
//     clients cannot see or change the settings that decide whether a tool
//     call may write outside the workspace. The proxy adds select options for
//     bash mode, sandbox network policy, and the four permission rules, applies
//     them through the kernel's local HTTP API, and answers
//     session/set_config_option for them itself.
//
// It also answers a few slash commands the kernel does not have (/status,
// /whitelist, /session) so the proxy's per-session state is inspectable from
// the chat itself.
//
// When the first argument is not `acp`, the proxy execs the real CLI, so the
// TUI, `run`, `serve` and every other subcommand behave exactly as before.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// version and defaultRealBinary are set at build time. The proxy answers only
// its exact --acp-proxy-version invocation; every other invocation either runs
// the ACP proxy or execs the caller override or the compiled-in vendor binary.
var (
	version           = "dev"
	defaultRealBinary string
)

func main() {
	if proxyVersionRequested(os.Args[1:]) {
		fmt.Println(version)
		return
	}
	real, err := realBinary()
	if err != nil {
		fmt.Fprintln(os.Stderr, "codearts-acp-proxy:", err)
		os.Exit(2)
	}
	proxied, err := dispatch(real, os.Args[0], os.Args[1:], os.Environ(), syscall.Exec, serve)
	if err == nil {
		return
	}
	if proxied {
		fmt.Fprintln(os.Stderr, "codearts-acp-proxy:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "codearts-acp-proxy: exec:", err)
	os.Exit(2)
}

// dispatch either replaces this process with the real CLI or runs the ACP
// proxy. Its injected functions keep the exec boundary testable without a
// subprocess replacing the test runner.
func dispatch(
	real, argv0 string,
	args, environ []string,
	execReal func(string, []string, []string) error,
	serveACP func(string, []string) error,
) (bool, error) {
	if !acpSelected(args) {
		return false, execReal(real, append([]string{argv0}, args...), environ)
	}
	return true, serveACP(real, args)
}

func proxyVersionRequested(args []string) bool {
	return len(args) == 1 && args[0] == "--acp-proxy-version"
}

// acpSelected reports whether the arguments select the stdio ACP server, the
// only transport a line proxy can sit in front of. `codearts acp` takes no
// subcommand position of its own, so the token has to be the first argument.
func acpSelected(args []string) bool {
	return len(args) > 0 && args[0] == "acp"
}

// realBinary locates the real CLI: a non-empty caller override first, then the
// linker-injected package default.
func realBinary() (string, error) {
	if p := os.Getenv("CODEARTS_ACP_REAL"); p != "" {
		return p, nil
	}
	if defaultRealBinary != "" {
		return defaultRealBinary, nil
	}
	return "", errors.New("real codearts path is not configured (set CODEARTS_ACP_REAL or build with main.defaultRealBinary)")
}

// serve starts the kernel on a private data directory and shuttles ACP frames
// between the client and it.
func serve(real string, args []string) error {
	base, err := baseDataDir()
	if err != nil {
		return err
	}
	root := stateRoot(base)
	run, err := prepareRunDir(base, root, os.Getpid())
	if err != nil {
		return err
	}
	defer run.cleanup()

	argv, port, err := kernelArgs(args)
	if err != nil {
		return err
	}
	cmd := exec.Command(real, argv...)
	cmd.Env = append(os.Environ(), "KERNEL_DATA_DIR="+run.dir, "OPENCODE_CONFIG="+run.config)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	state := newProxyState(os.Stdout, newKernel(fmt.Sprintf("http://127.0.0.1:%d", port)), newStore(root))
	// The kernel falls back to a random port when the one it was given is
	// taken, and the proxy would then be talking to nothing. A kernel that
	// ignores KERNEL_DATA_DIR is just as bad: the chat would silently share the
	// account's settings. Both show up here instead of in a user report.
	go func() {
		if err := state.kernel.waitReady(); err != nil {
			fmt.Fprintf(os.Stderr, "codearts-acp-proxy: kernel settings API on port %d: %v\n", port, err)
			return
		}
		if _, err := os.Stat(filepath.Join(run.dir, "log")); err != nil {
			fmt.Fprintf(os.Stderr, "codearts-acp-proxy: kernel is not writing to %s; the launcher probably overrides KERNEL_DATA_DIR\n", run.dir)
		}
	}()
	return proxyProcess(os.Stdin, stdin, stdout, cmd.Wait, state)
}

// kernelArgs appends the HTTP port the proxy talks to the kernel on, unless the
// caller already chose one.
func kernelArgs(args []string) ([]string, int, error) {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--port":
			if i+1 >= len(args) {
				return nil, 0, errors.New("--port needs a value")
			}
			port, err := strconv.Atoi(args[i+1])
			if err != nil || port <= 0 || port > 65535 {
				return nil, 0, fmt.Errorf("invalid --port %q", args[i+1])
			}
			return args, port, nil
		case strings.HasPrefix(args[i], "--port="):
			port, err := strconv.Atoi(strings.TrimPrefix(args[i], "--port="))
			if err != nil || port <= 0 || port > 65535 {
				return nil, 0, fmt.Errorf("invalid --port %q", args[i])
			}
			return args, port, nil
		}
	}
	port, err := freePort()
	if err != nil {
		return nil, 0, err
	}
	return append(append([]string{}, args...), "--port", strconv.Itoa(port)), port, nil
}

// freePort reserves a loopback port for the kernel to listen on. The kernel
// silently falls back to a random port when it cannot bind, which would leave
// the proxy without an address for its settings calls.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// proxyProcess forwards frames until the client or the kernel goes away. The
// kernel exits on stdin EOF, so closing its stdin is what ends it.
func proxyProcess(
	clientIn io.ReadCloser,
	vendorIn io.WriteCloser,
	vendorOut io.Reader,
	waitVendor func() error,
	state *proxyState,
) error {
	var closeVendorIn sync.Once
	closeInput := func() {
		closeVendorIn.Do(func() { _ = vendorIn.Close() })
	}
	go func() {
		forward(clientIn, vendorIn, state.interceptClient)
		closeInput()
	}()
	forward(vendorOut, state.out, state.rewriteServer)
	_ = clientIn.Close()
	closeInput()
	return waitVendor()
}

// forward copies newline-delimited frames from src to dst, passing each one
// through transform. A dropped frame is simply not written.
func forward(src io.Reader, dst io.Writer, transform func(line []byte) []byte) {
	r := bufio.NewReaderSize(src, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			if out := transform(line); len(out) > 0 {
				writeAll(dst, out)
			}
		}
		if err != nil {
			return
		}
	}
}

func writeAll(dst io.Writer, p []byte) {
	for len(p) > 0 {
		n, err := dst.Write(p)
		p = p[n:]
		if err != nil || n == 0 {
			return
		}
	}
}
