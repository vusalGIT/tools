package apsta

import (
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The generated files are checked by the installed programs themselves, in
// check-only modes that change nothing.
func TestConfigsAcceptedByRealTools(t *testing.T) {
	subnet := netip.MustParsePrefix("10.42.42.0/24")
	dir := t.TempDir()
	if _, err := exec.LookPath("dnsmasq"); err == nil {
		for _, share := range []bool{true, false} {
			path := filepath.Join(dir, "dnsmasq.conf")
			os.WriteFile(path, []byte(dnsmasqConf(subnet, filepath.Join(dir, "leases"), share)), 0o644)
			if out, err := exec.Command("dnsmasq", "--test", "--conf-file="+path).CombinedOutput(); err != nil {
				t.Error("share", share, string(out), err)
			}
		}
	} else {
		t.Log("dnsmasq not installed: skipped")
	}
	// An unprivileged, empty network namespace; -c only checks.
	if err := exec.Command("unshare", "-rn", "nft", "list", "ruleset").Run(); err != nil {
		t.Log("nft check unavailable here: skipped")
		return
	}
	for _, rules := range []string{natRules(subnet), blockRules()} {
		cmd := exec.Command("unshare", "-rn", "nft", "-c", "-f", "-")
		stdin, _ := cmd.StdinPipe()
		go func() { stdin.Write([]byte(rules)); stdin.Close() }()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Error(rules, string(out), err)
		}
	}
}
