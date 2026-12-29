//go:build !windows

package localpolicy

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func executionIdentity(name string) (*user.User, uint32, uint32, []uint32, error) {
	if name == "" {
		return nil, 0, 0, nil, errors.New("terminal and commands require a configured non-root execution user")
	}
	u, e := user.Lookup(name)
	if e != nil {
		return nil, 0, 0, nil, errors.New("execution user does not exist")
	}
	uid, e := strconv.ParseUint(u.Uid, 10, 32)
	if e != nil || uid == 0 {
		return nil, 0, 0, nil, errors.New("execution user must have a non-root numeric UID")
	}
	gid, e := strconv.ParseUint(u.Gid, 10, 32)
	if e != nil {
		return nil, 0, 0, nil, errors.New("execution group has invalid GID")
	}
	if os.Geteuid() != 0 && uint64(os.Geteuid()) != uid {
		return nil, 0, 0, nil, errors.New("Agent must run as root or as its configured execution user")
	}
	if err := validateExecutionHome(u.HomeDir); err != nil {
		return nil, 0, 0, nil, err
	}
	groupIDs, e := u.GroupIds()
	if e != nil {
		return nil, 0, 0, nil, e
	}
	groups := make([]uint32, 0, len(groupIDs))
	for _, id := range groupIDs {
		g, e := strconv.ParseUint(id, 10, 32)
		if e != nil {
			return nil, 0, 0, nil, e
		}
		groups = append(groups, uint32(g))
	}
	return u, uint32(uid), uint32(gid), groups, nil
}
func validateExecutionHome(home string) error {
	if !filepath.IsAbs(home) {
		return errors.New("execution user requires an absolute home directory")
	}
	if info, err := os.Stat(home); err != nil || !info.IsDir() {
		return errors.New("execution home is missing or inaccessible; check the account and service sandbox")
	}
	return nil
}

// TerminalShell checks the same local account at startup and on each open.
// A shared home directory does not identify an account.
func TerminalShell(name string) (string, error) {
	u, _, _, _, err := executionIdentity(name)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return "", errors.New("cannot read local terminal accounts")
	}
	return accountShell(u, string(data), runtime.GOOS == "linux")
}

func accountShell(u *user.User, passwd string, localRequired bool) (string, error) {
	shell := ""
	found := false
	for _, line := range strings.Split(passwd, "\n") {
		fields := strings.Split(line, ":")
		if fields[0] != u.Username {
			continue
		}
		if found || len(fields) != 7 || fields[2] != u.Uid || fields[3] != u.Gid || fields[5] != u.HomeDir {
			return "", errors.New("terminal account does not match local passwd entry")
		}
		found, shell = true, fields[6]
	}
	if !found {
		if localRequired {
			return "", errors.New("terminal requires a local execution account in /etc/passwd")
		}
		// macOS directory-service accounts may not appear in /etc/passwd.
		shell = "/bin/sh"
	}
	if !filepath.IsAbs(shell) || filepath.Base(shell) == "nologin" || filepath.Base(shell) == "false" {
		return "", errors.New("terminal requires an enabled login shell with an absolute path")
	}
	target, err := filepath.EvalSymlinks(shell)
	if err != nil || filepath.Base(target) == "nologin" || filepath.Base(target) == "false" {
		return "", errors.New("terminal shell is missing or disabled")
	}
	if info, err := os.Stat(target); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", errors.New("terminal shell must be an executable file")
	}
	return shell, nil
}

func ValidateExecutionUser(name string) error { _, _, _, _, e := executionIdentity(name); return e }
func PrepareCommand(cmd *exec.Cmd, name string) error {
	u, uid, gid, groups, e := executionIdentity(name)
	if e != nil {
		return e
	}
	cmd.Dir = u.HomeDir
	// Credentials and Hub settings must not enter a remote shell's environment.
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + u.HomeDir, "USER=" + u.Username, "LOGNAME=" + u.Username, "TERM=xterm-256color", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	if os.Geteuid() == 0 {
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uid, Gid: gid, Groups: groups}
	}
	return nil
}
func ExecutionHome(name string) (string, error) {
	u, _, _, _, e := executionIdentity(name)
	if e != nil {
		return "", fmt.Errorf("execution identity: %w", e)
	}
	return u.HomeDir, nil
}

const nonblockingOpen = syscall.O_NONBLOCK
