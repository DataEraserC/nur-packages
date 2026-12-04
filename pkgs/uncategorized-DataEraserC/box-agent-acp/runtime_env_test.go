package main

import (
	"reflect"
	"testing"
)

func setRuntimeDefaults(t *testing.T, sandboxPython, shell string) {
	t.Helper()
	oldSandbox, oldShell := defaultSandboxPython, defaultShell
	defaultSandboxPython, defaultShell = sandboxPython, shell
	t.Cleanup(func() { defaultSandboxPython, defaultShell = oldSandbox, oldShell })
}

func TestHostRuntimeEnvWithoutDefaultsLeavesEnvAlone(t *testing.T) {
	setRuntimeDefaults(t, "", "")
	env := []string{"PATH=/bin", "SHELL=/bin/bash"}
	if got := hostRuntimeEnv(env); !reflect.DeepEqual(got, env) {
		t.Fatalf("env changed: %q", got)
	}
}

func TestHostRuntimeEnvSuppliesSandboxPython(t *testing.T) {
	setRuntimeDefaults(t, "/sandbox/bin/python", "")
	env := hostRuntimeEnv([]string{"PATH=/bin"})
	if got := getenv(env, "BOX_AGENT_SANDBOX_PYTHON"); got != "/sandbox/bin/python" {
		t.Fatalf("sandbox python = %q", got)
	}
	if got := getenv(env, "PATH"); got != "/bin" {
		t.Fatalf("PATH = %q", got)
	}
}

func TestHostRuntimeEnvKeepsCallerPython(t *testing.T) {
	setRuntimeDefaults(t, "/sandbox/bin/python", "")
	for _, key := range []string{"BOX_AGENT_SANDBOX_PYTHON", "BOX_AGENT_BUNDLED_PYTHON"} {
		env := hostRuntimeEnv([]string{key + "=/mine/bin/python"})
		if len(env) != 1 || env[0] != key+"=/mine/bin/python" {
			t.Fatalf("caller's %s overridden: %q", key, env)
		}
	}
}

func TestHostRuntimeEnvPointsBashShellAtShim(t *testing.T) {
	setRuntimeDefaults(t, "", "/sandbox/bin/bash")
	for _, shell := range []string{"/run/current-system/sw/bin/bash", ""} {
		env := []string{"PATH=/bin"}
		if shell != "" {
			env = append(env, "SHELL="+shell)
		}
		got := hostRuntimeEnv(env)
		if value := getenv(got, "SHELL"); value != "/sandbox/bin/bash" {
			t.Fatalf("SHELL(%q) = %q", shell, value)
		}
		if value := getenv(got, "PATH"); value != "/bin" {
			t.Fatalf("SHELL(%q): PATH changed to %q", shell, value)
		}
	}
}

func TestHostRuntimeEnvKeepsOtherShellAndShimsPath(t *testing.T) {
	setRuntimeDefaults(t, "", "/sandbox/bin/bash")
	env := hostRuntimeEnv([]string{"PATH=/a:/b", "SHELL=/bin/zsh"})
	if got := getenv(env, "SHELL"); got != "/bin/zsh" {
		t.Fatalf("SHELL = %q", got)
	}
	if got := getenv(env, "PATH"); got != "/sandbox/bin:/a:/b" {
		t.Fatalf("PATH = %q", got)
	}
}
