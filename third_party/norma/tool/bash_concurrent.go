// Modified for the independent artex-harness Norma core (2026-12-12).
// Original Norma portions: Apache-2.0; derived distribution: AGPL-3.0. See NOTICE.

package tool

import (
	"encoding/json"
	"strings"
)

// shellCommandReadOnly classifies a shell command as safe to run alongside
// other concurrency-safe tools. It is intentionally conservative: an unknown
// command, a redirect, a substitution, a background marker, or a shell that
// would evaluate arbitrary code returns false (exclusive execution).
//
// This classification ONLY decides overlap in the streaming executor. It does
// not grant permission, skip the PreToolUse hook (guard/intercept), or change
// interrupt safety — Bash keeps ReadOnly unset, so approvals and the audit
// chain run exactly as before. The family comes from the same resolver that
// picks the executing shell, so Windows/PowerShell gets PowerShell grammar
// instead of POSIX grammar.
func shellCommandReadOnly(fam ShellFamily, command string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}
	// Command/process substitution can run anything; backticks are the legacy
	// spelling of the same escape.
	if strings.Contains(command, "$(") || strings.Contains(command, "`") {
		return false
	}
	segments, ok := splitShellCommands(command)
	if !ok || len(segments) == 0 {
		return false
	}
	for _, seg := range segments {
		if !segmentReadOnly(fam, seg) {
			return false
		}
	}
	return true
}

// splitShellCommands splits a command line on ;, newline, |, || and && while
// respecting single/double quotes. Any other shell metacharacter that can
// redirect, background, group, or substitute is rejected instead of guessed at.
func splitShellCommands(s string) ([]string, bool) {
	var out []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if seg := strings.TrimSpace(cur.String()); seg != "" {
			out = append(out, seg)
		}
		cur.Reset()
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			cur.WriteByte(c)
			if c == '\\' && quote == '"' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			cur.WriteByte(c)
		case '\\':
			if i+1 < len(s) {
				i++
				cur.WriteByte('\\')
				cur.WriteByte(s[i])
			}
		case ';', '\n':
			flush()
		case '|':
			if i+1 < len(s) && s[i+1] == '|' {
				i++
			}
			flush()
		case '&':
			if i+1 < len(s) && s[i+1] == '&' {
				i++
				flush()
				continue
			}
			return nil, false // background job
		case '>', '<', '(', ')', '{', '}', '!':
			return nil, false
		default:
			cur.WriteByte(c)
		}
	}
	if quote != 0 {
		return nil, false // unterminated quote: do not guess
	}
	flush()
	return out, true
}

func segmentReadOnly(fam ShellFamily, seg string) bool {
	fields := strings.Fields(seg)
	if len(fields) == 0 {
		return false
	}
	// Skip leading VAR=value assignments (POSIX) so `LANG=C ls` still counts.
	for len(fields) > 1 && strings.Contains(fields[0], "=") && !strings.HasPrefix(fields[0], "=") {
		fields = fields[1:]
	}
	name := strings.ToLower(strings.Trim(fields[0], `"'`))
	if name == "" {
		return false
	}
	args := fields[1:]
	switch fam {
	case FamilyPwsh, FamilyPowerShell:
		return powershellCommandReadOnly(name, args)
	default:
		return posixCommandReadOnly(name, args)
	}
}

var posixReadOnly = map[string]bool{
	"ls": true, "cat": true, "head": true, "tail": true, "wc": true,
	"grep": true, "egrep": true, "fgrep": true, "rg": true, "file": true,
	"stat": true, "du": true, "df": true, "pwd": true, "echo": true,
	"printf": true, "which": true, "whereis": true, "id": true, "whoami": true,
	"uname": true, "date": true, "printenv": true, "sort": true, "uniq": true,
	"cut": true, "tr": true, "column": true, "basename": true, "dirname": true,
	"realpath": true, "readlink": true, "md5sum": true, "sha1sum": true,
	"sha256sum": true, "sha512sum": true, "xxd": true, "od": true, "hexdump": true,
	"tree": true, "jq": true, "diff": true, "comm": true, "cmp": true,
	"nl": true, "tac": true, "rev": true, "fold": true, "fmt": true, "pr": true,
	"ps": true, "free": true, "uptime": true, "nproc": true, "lsof": true,
	"ss": true, "netstat": true, "dig": true, "nslookup": true,
	"host": true, "arch": true, "getconf": true, "locale": true,
}

func posixCommandReadOnly(name string, args []string) bool {
	switch name {
	case "git":
		return gitReadOnly(args)
	case "find":
		return findReadOnly(args)
	case "sort":
		return !hasArg(args, "-o", "--output")
	case "tree":
		return !hasArg(args, "-o")
	case "date":
		return !hasArg(args, "-s", "--set")
	}
	if posixReadOnly[name] {
		return true
	}
	return false
}

// gitReadOnly allows inspection subcommands. Anything that can create, move,
// delete, fetch, or execute (checkout, clean, reset, apply, config writes,
// submodule, filter-branch, …) is excluded.
func gitReadOnly(args []string) bool {
	if len(args) == 0 {
		return false
	}
	sub := strings.ToLower(args[0])
	rest := args[1:]
	has := func(flags ...string) bool {
		for _, a := range rest {
			for _, f := range flags {
				if a == f || strings.HasPrefix(a, f+"=") {
					return true
				}
			}
		}
		return false
	}
	switch sub {
	case "status", "log", "diff", "show", "rev-parse", "ls-files", "ls-tree",
		"cat-file", "describe", "blame", "grep", "shortlog",
		"show-ref", "for-each-ref", "name-rev", "merge-base", "cherry",
		"whatchanged", "count-objects", "fsck":
		return true
	case "branch":
		if has("-d", "-D", "-m", "-M", "-c", "-C", "--delete", "--move", "--copy", "--set-upstream-to", "-u") {
			return false
		}
		// `git branch NAME` creates a branch; listing/verbose flags are read-only.
		for _, a := range rest {
			if !strings.HasPrefix(a, "-") {
				return false
			}
		}
		return true
	case "tag":
		if has("-d", "--delete", "-a", "-s", "-f", "--force", "-m") {
			return false
		}
		// `git tag NAME` creates a tag.
		for _, a := range rest {
			if !strings.HasPrefix(a, "-") {
				return false
			}
		}
		return true
	case "reflog":
		return len(rest) == 0 || (rest[0] != "expire" && rest[0] != "delete" && rest[0] != "drop")
	case "remote":
		return len(rest) == 0 || rest[0] == "-v" || rest[0] == "show" || rest[0] == "get-url"
	case "config":
		return has("--get", "--get-all", "--list", "-l", "--show-origin")
	case "stash":
		return len(rest) > 0 && (rest[0] == "list" || rest[0] == "show")
	case "worktree":
		return len(rest) > 0 && rest[0] == "list"
	}
	return false
}

// hasArg matches an exact flag or its --flag=value spelling.
func hasArg(args []string, names ...string) bool {
	for _, a := range args {
		for _, n := range names {
			if a == n || strings.HasPrefix(a, n+"=") {
				return true
			}
		}
	}
	return false
}

func findReadOnly(args []string) bool {
	for _, a := range args {
		switch a {
		case "-exec", "-execdir", "-ok", "-okdir", "-delete", "-fprint", "-fprint0", "-fprintf", "-fls":
			return false
		}
	}
	return true
}

var powershellReadOnly = map[string]bool{
	"get-childitem": true, "gci": true, "ls": true, "dir": true,
	"get-content": true, "gc": true, "cat": true, "type": true,
	"select-string": true, "sls": true, "get-item": true, "gi": true,
	"get-location": true, "gl": true, "pwd": true, "get-process": true,
	"gps": true, "ps": true, "get-service": true, "gsv": true,
	"test-path": true, "resolve-path": true, "get-date": true,
	"get-command": true, "gcm": true, "get-help": true, "help": true,
	"get-member": true, "gm": true, "measure-object": true, "measure": true,
	"where-object": true, "where": true, "sort-object": true, "sort": true,
	"select-object": true, "select": true, "format-table": true, "ft": true,
	"format-list": true, "fl": true, "write-output": true, "write": true,
	"echo": true, "write-host": true, "out-string": true, "get-variable": true,
	"gv": true, "get-history": true, "h": true, "get-filehash": true,
	"get-acl": true, "get-netipaddress": true, "get-netadapter": true,
	"get-ciminstance": true, "gcim": true,
	"get-wmiobject": true, "gwmi": true, "test-connection": true,
}

func powershellCommandReadOnly(name string, args []string) bool {
	return powershellReadOnly[name]
}

// bashConcurrent is the Bash tool's concurrency gate. Background commands are
// excluded even when the command itself looks read-only: the call returns
// immediately while a process keeps running.
func bashConcurrent(in json.RawMessage) bool {
	var v struct {
		Command         string `json:"command"`
		RunInBackground bool   `json:"run_in_background"`
	}
	if err := json.Unmarshal(in, &v); err != nil {
		return false
	}
	if v.RunInBackground {
		return false
	}
	return shellCommandReadOnly(CurrentShell().Family, v.Command)
}
