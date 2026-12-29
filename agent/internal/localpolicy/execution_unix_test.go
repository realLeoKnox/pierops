//go:build !windows

package localpolicy

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalExecutionIdentityAndEnvironment(t *testing.T) {
	if e := ValidateExecutionUser(""); e == nil {
		t.Fatal("empty execution user accepted")
	}
	if e := ValidateExecutionUser("root"); e == nil {
		t.Fatal("root execution user accepted")
	}
	u, e := user.Current()
	if e != nil || u.Uid == "0" {
		t.Skip("non-root fixture required")
	}
	t.Setenv("AGENT_TOKEN", "test-only-env-marker")
	cmd := exec.Command("/bin/sh", "-c", "true")
	if e := PrepareCommand(cmd, u.Username); e != nil {
		t.Fatal(e)
	}
	for _, value := range cmd.Env {
		if strings.Contains(value, "AGENT_") || strings.Contains(value, "test-only-env-marker") {
			t.Fatal("Agent environment leaked")
		}
	}
	if cmd.Dir != u.HomeDir {
		t.Fatal("execution home not applied")
	}
	if os.Geteuid() != 0 && cmd.SysProcAttr != nil && cmd.SysProcAttr.Credential != nil {
		t.Fatal("unneeded identity switch")
	}
}

func TestExecutionHomePreflight(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, home := range []string{"", "relative", filepath.Join(dir, "missing"), file} {
		if validateExecutionHome(home) == nil {
			t.Fatal("unusable home accepted")
		}
	}
	if err := validateExecutionHome(dir); err != nil {
		t.Fatal(err)
	}
}

func TestAccountShellExactIdentity(t *testing.T) {
	u := &user.User{Username: "ops", Uid: "123", Gid: "456", HomeDir: "/shared"}
	const prefix = "ops:x:123:456:ops:/shared:"
	const other = "ops2:x:124:456:other:/shared:/bin/false\n"
	shell, err := accountShell(u, other+prefix+"/bin/sh", true)
	if err != nil || shell != "/bin/sh" {
		t.Fatal("wrong shared-home account", err)
	}
	file := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := file + "-link"
	if err := os.Symlink("/bin/false", link); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{other, prefix, prefix + "sh", prefix + "/usr/sbin/nologin", prefix + "/bin/false", prefix + link, prefix + file, prefix + file + "-missing", prefix + "/bin/sh\n" + prefix + "/bin/sh", "ops:x:125:456::/shared:/bin/sh", "ops:x:123:456::/other:/bin/sh"} {
		if _, err := accountShell(u, line, true); err == nil {
			t.Fatal("invalid terminal account accepted", line)
		}
	}
}

func TestTerminalShellCurrentNonRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires a non-root test user")
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TerminalShell(u.Username); err != nil {
		t.Fatal(err)
	}
}
