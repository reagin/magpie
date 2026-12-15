package codex

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/platform/proc"
)

// runOut is what a command prints, trimmed, "" when it fails; a var so
// tests can fake it.
var runOut = func(name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, _ := proc.CommandContext(ctx, name, args...).Output()
	return strings.TrimSpace(string(out))
}

// sysRoot is where system reads a Linux system's files from; a var so
// tests can give one of their own.
var sysRoot = "/"

var versionRE = lazyre.New(`\d+(\.\d+)+`)

// system names the system goos and the machine goarch as Codex CLI does
// in its User-Agent, through the os_info crate (codex-rs
// login/src/auth/default_client.rs get_codex_user_agent): "Mac OS 26.6.0"
// on arm64, "Windows 10.0.26100" on x86_64, and on Linux the distribution
// and its version on the machine `uname -m` names, so "Debian 13.0.0;
// aarch64" in magpie's Docker image (linuxOS). Naming the kernel's
// release ("Linux 6.12.48; arm64") says a system no Codex client has.
func system(goos, goarch string) (name, arch string) {
	three := func(v string) string {
		for strings.Count(v, ".") < 2 {
			v += ".0"
		}
		return v
	}
	arch = map[string]string{"arm64": "arm64", "amd64": "x86_64"}[goarch]
	if arch == "" {
		arch = goarch
	}
	switch goos {
	case "darwin":
		if v := versionRE.FindString(runOut("sw_vers", "-productVersion")); v != "" {
			return "Mac OS " + three(v), arch
		}
		return "Mac OS", arch
	case "windows":
		if v := versionRE.FindString(runOut("cmd", "/c", "ver")); v != "" { // "Microsoft Windows [Version 10.0.26100.4652]"
			if parts := strings.Split(v, "."); len(parts) > 3 {
				v = strings.Join(parts[:3], ".")
			}
			return "Windows " + v, arch
		}
		return "Windows", arch
	}
	// on Linux os_info's machine is uname's: aarch64 where Go says arm64
	if m := runOut("uname", "-m"); m != "" && !strings.ContainsAny(m, " \t\n") {
		arch = m
	} else if goarch == "arm64" {
		arch = "aarch64"
	}
	return linuxOS(sysRoot), arch
}

// linuxIDs are the names os_info 3.14, the one Codex 0.172 is built with,
// gives the distributions it knows by etc/os-release's ID.
var linuxIDs = map[string]string{
	"almalinux": "AlmaLinux", "alpaquita": "Alpaquita Linux", "alpine": "Alpine Linux",
	"altlinux": "ALT Linux", "amzn": "Amazon Linux AMI", "aosc": "AOSC OS",
	"arch": "Arch Linux", "archarm": "Arch Linux", "artix": "Artix Linux",
	"bluefin": "Bluefin", "cachyos": "CachyOS Linux", "centos": "CentOS",
	"debian": "Debian", "elementary": "Elementary OS", "fedora": "Fedora",
	"instantos": "instantOS", "kali": "Kali Linux", "manjaro-arm": "Manjaro",
	"linuxmint": "Linux Mint", "mariner": "Mariner", "nixos": "NixOS",
	"nobara": "Nobara Linux", "Uos": "UOS", "opencloudos": "OpenCloudOS",
	"openEuler": "EulerOS", "ol": "Oracle Linux", "opensuse": "openSUSE",
	"opensuse-leap": "openSUSE", "opensuse-microos": "openSUSE",
	"opensuse-tumbleweed": "openSUSE", "pika": "PikaOS",
	"rhel": "Red Hat Enterprise Linux", "rocky": "Rocky Linux",
	"sled": "SUSE Linux Enterprise Server", "sles": "SUSE Linux Enterprise Server",
	"sles_sap": "SUSE Linux Enterprise Server", "ubuntu": "Ubuntu",
	"ultramarine": "Ultramarine Linux", "void": "Void Linux", "zorin": "Zorin OS",
}

// linuxOS names the Linux system under root as os_info does from its
// etc/os-release: the distribution its ID names and its VERSION_ID, made
// major.minor.patch when it is numbers ("24.04" is "24.4.0", "13"
// "13.0.0"), else kept as written; Debian with an etc/rpi-issue is
// Raspberry Pi OS. A distribution os_info doesn't know, or no
// os-release, is "Linux Unknown", and a version not given "Unknown".
func linuxOS(root string) string {
	b, _ := os.ReadFile(filepath.Join(root, "etc", "os-release"))
	key := func(k string) string {
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(line, k+"="); ok {
				return strings.Trim(v, "\" \t\r")
			}
		}
		return ""
	}
	id := key("ID")
	name, ok := linuxIDs[id]
	if !ok {
		return "Linux Unknown"
	}
	if id == "debian" {
		if _, err := os.Stat(filepath.Join(root, "etc", "rpi-issue")); err == nil {
			name = "Raspberry Pi OS"
		}
	}
	v := key("VERSION_ID")
	if v == "" {
		return name + " Unknown"
	}
	return name + " " + osVersion(v)
}

// osVersion is a version as os_info writes it: up to three numbers
// joined by dots, a missing one 0, else the text as it is.
func osVersion(v string) string {
	parts := strings.Split(strings.TrimSpace(v), ".")
	if len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1] // as Rust's split_terminator, which leaves out a trailing empty part
	}
	if len(parts) > 3 {
		return v
	}
	n := []string{"0", "0", "0"}
	for i, p := range parts {
		x, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return v
		}
		n[i] = strconv.FormatUint(x, 10)
	}
	return strings.Join(n, ".")
}
