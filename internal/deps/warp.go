package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/snowarch/inir-cli/internal/prebuilt"
)

var warpVersion = regexp.MustCompile(`[0-9]+([.][0-9]+)+`)

func warpRelease(data string, fallback []string) []string {
	for _, record := range strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n\n") {
		fields := map[string]string{}
		for _, line := range strings.Split(record, "\n") {
			if k, v, ok := strings.Cut(line, ": "); ok {
				fields[k] = v
			}
		}
		if fields["Package"] != "cloudflare-warp" || fields["Architecture"] != "" && fields["Architecture"] != "amd64" {
			continue
		}
		name, version, sum := fields["Filename"], fields["Version"], fields["SHA256"]
		if filepath.IsLocal(name) && strings.HasSuffix(name, ".deb") && version != "" && warpVersion.FindString(version) == version && regexp.MustCompile("^[a-fA-F0-9]{64}$").MatchString(sum) {
			return []string{version, name, sum}
		}
	}
	return fallback
}

func WarpCommand(ctx context.Context, args []string, in *os.File, out, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Fprintln(out, "void-warp-v1")
		return 0
	}
	if len(args) == 2 && args[0] == "service" && (args[1] == "check" || args[1] == "enable") {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return warpService("/etc/sv/warp-svc", "/var/service/warp-svc", args[1] == "enable", func(argv ...string) error {
			if runProviderPrivileged(ctx, "auto", argv, in, stderr, stderr) != 0 {
				return fmt.Errorf("WARP service: %s failed", argv[0])
			}
			return nil
		})
	}
	if len(args) != 9 || !slices.Contains([]string{"install", "refresh"}, args[0]) || !slices.Contains([]string{"true", "false"}, args[1]) {
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	distro, err := DetectDistribution("/")
	if err != nil || distro.Group != "void" || runtime.GOARCH != "amd64" {
		fmt.Fprintln(stderr, "WARP requires Void x86_64")
		return 1
	}
	if args[0] == "refresh" {
		if _, err := os.Stat(args[2]); err != nil {
			run, _ := os.ReadFile("/etc/sv/warp-svc/run")
			if st, err := os.Stat("/usr/local/bin/warp-cli"); err != nil || st.Mode()&0111 == 0 || !strings.Contains(string(run), "# Managed by iNiR.") {
				return 0
			}
		}
	}
	ldd, err := exec.CommandContext(ctx, "ldd", "--version").CombinedOutput()
	if err != nil || strings.Contains(strings.ToLower(string(ldd)), "musl") {
		fmt.Fprintln(stderr, "WARP requires glibc")
		return 1
	}
	var metadata []byte
	if args[3] != "" {
		metadata, err = os.ReadFile(args[3])
	} else {
		metadata, err = exec.CommandContext(ctx, "curl", "-fsSL", "--max-time", "15", "--", args[4]).Output()
	}
	if err != nil {
		metadata = nil
	}
	release := warpRelease(string(metadata), args[6:])
	version, name, sum := release[0], release[1], release[2]
	root := func(argv ...string) error {
		if code := runProviderPrivileged(ctx, "auto", argv, in, stderr, stderr); code != 0 {
			return fmt.Errorf("%s exited %d", argv[0], code)
		}
		return nil
	}
	flags := []string{"xbps-install", "-S"}
	if args[1] == "false" {
		flags = append(flags, "-y")
	}
	var missing []string
	for _, pkg := range strings.Fields("binutils dbus-libs libpcap nftables nss tpm2-tss") {
		if exec.CommandContext(ctx, "xbps-query", "-p", "pkgver", pkg).Run() != nil {
			missing = append(missing, pkg)
		}
	}
	if len(missing) > 0 && root(append(flags, missing...)...) != nil {
		return 1
	}
	installed, _ := exec.CommandContext(ctx, "warp-cli", "--version").Output()
	current := warpVersion.FindString(string(installed))
	if current != "" && current != version {
		sort := exec.CommandContext(ctx, "sort", "-V")
		sort.Stdin = strings.NewReader(current + "\n" + version + "\n")
		sorted, err := sort.Output()
		if err != nil {
			return 1
		}
		if strings.HasPrefix(string(sorted), version+"\n") {
			return 0
		}
	}
	if current != version {
		if err := installWarp(ctx, strings.TrimRight(args[5], "/")+"/"+strings.TrimLeft(name, "/"), sum, version, root); err != nil {
			fmt.Fprintln(stderr, "WARP:", err)
			return 1
		}
		if target, _ := os.Readlink("/var/service/warp-svc"); target == "/etc/sv/warp-svc" && managedWarpRun(target+"/run") {
			if err := root("sv", "restart", "/var/service/warp-svc"); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
		}
	}
	record, err := json.Marshal(map[string]any{"schema": 1, "provider": "cloudflare-apt-metadata", "version": version, "filename": name, "sha256": sum})
	if err == nil {
		err = writeProviderRecord(args[2], string(record))
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(out, "Cloudflare WARP", version)
	return 10
}

func installWarp(ctx context.Context, url, sum, version string, root func(...string) error) error {
	tmp, err := os.MkdirTemp("", "inir-warp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	archive := filepath.Join(tmp, "warp.deb")
	if _, err = prebuilt.InstallFile(ctx, prebuilt.FileOptions{URL: url, SHA256: sum, Target: archive, Mode: 0600}); err != nil {
		return err
	}
	members, err := exec.CommandContext(ctx, "ar", "t", archive).Output()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(strings.Fields(string(members)), func(member string) bool {
		return slices.Contains([]string{"data.tar.xz", "data.tar.gz", "data.tar.zst", "data.tar.bz2", "data.tar"}, member)
	})
	if i < 0 {
		return fmt.Errorf("missing WARP data archive")
	}
	member := strings.Fields(string(members))[i]
	blob := filepath.Join(tmp, member)
	f, err := os.Create(blob)
	if err != nil {
		return err
	}
	ar := exec.CommandContext(ctx, "ar", "p", archive, member)
	ar.Stdout = f
	err = ar.Run()
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	names, err := exec.CommandContext(ctx, "tar", "-tf", blob).Output()
	if err != nil {
		return err
	}
	bins := []string{"warp-cli", "warp-svc"}
	for _, bin := range bins {
		var path string
		for _, line := range strings.Split(string(names), "\n") {
			if filepath.Base(line) == bin && filepath.IsLocal(line) {
				if path != "" {
					return fmt.Errorf("duplicate %s", bin)
				}
				path = line
			}
		}
		if path == "" {
			return fmt.Errorf("missing %s", bin)
		}
		f, err := os.OpenFile(filepath.Join(tmp, bin), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, "tar", "-xOf", blob, "--", path)
		cmd.Stdout = f
		err = cmd.Run()
		closeErr = f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if st, err := os.Stat(f.Name()); err != nil || st.Size() == 0 {
			return fmt.Errorf("empty %s", bin)
		}
	}
	v, err := exec.CommandContext(ctx, filepath.Join(tmp, "warp-cli"), "--version").Output()
	if err != nil || warpVersion.FindString(string(v)) != version {
		return fmt.Errorf("invalid WARP version")
	}
	for _, bin := range bins {
		if err := root("install", "-Dm755", filepath.Join(tmp, bin), "/usr/local/bin/"+bin); err != nil {
			return err
		}
	}
	return nil
}

func managedWarpRun(path string) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	body, err := os.ReadFile(path)
	return err == nil && strings.Contains("\n"+string(body), "\n# Managed by iNiR.")
}

func warpService(dir, link string, enable bool, root func(...string) error) int {
	run, log := dir+"/run", dir+"/log/run"
	if st, e := os.Lstat(dir); !os.IsNotExist(e) && (e != nil || !st.IsDir() || !managedWarpRun(run)) {
		return 0
	}
	if st, e := os.Lstat(dir + "/log"); !os.IsNotExist(e) && (e != nil || !st.IsDir()) {
		return 0
	}
	target, e := os.Readlink(link)
	if !os.IsNotExist(e) && (e != nil || target != dir) {
		return 0
	}
	logger, e := os.Lstat(log)
	if !os.IsNotExist(e) && (e != nil || !logger.Mode().IsRegular() || logger.Mode()&0111 == 0 && !managedWarpRun(log)) {
		return 0
	}
	if st, e := os.Stat(run); e == nil && st.Mode()&0111 != 0 && logger != nil && logger.Mode()&0111 != 0 && target == dir {
		return 0
	}
	if !enable {
		return 10
	}
	if root("mkdir", "-p", dir+"/log", "/var/lib/cloudflare-warp", "/run/cloudflare-warp", "/var/log/cloudflare-warp") != nil {
		return 1
	}
	tmp, err := os.MkdirTemp("", "inir-warp-service-")
	if err != nil {
		return 1
	}
	defer os.RemoveAll(tmp)
	for _, path := range []string{run, log} {
		body := "mkdir -p /var/lib/cloudflare-warp /run/cloudflare-warp /var/log/cloudflare-warp\nexec /usr/local/bin/warp-svc\n"
		if path == log {
			if logger != nil && !managedWarpRun(log) {
				continue
			}
			body = "exec vlogger -t warp-svc -p daemon\n"
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) && !managedWarpRun(path) {
			return 1
		}
		if os.WriteFile(tmp+"/run", []byte("#!/bin/sh\n# Managed by iNiR.\n"+body), 0600) != nil || root("install", "-m", "0755", tmp+"/run", path) != nil {
			return 1
		}
	}
	if err := serviceLink(dir, link, root); err != nil {
		return 1
	}
	_ = root("sv", "exit", link)
	return 0
}
