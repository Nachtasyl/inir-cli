package theme

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ColorRoot recognises the current data-only payload and older installed trees.
func ColorRoot(root string) string {
	current := filepath.Join(root, "defaults", "colors")
	if info, err := os.Stat(filepath.Join(current, "targets")); err == nil && info.IsDir() {
		return current
	}
	return filepath.Join(root, "scripts", "colors")
}

func AccelPath() string {
	if bin := os.Getenv("INIR_ACCEL"); bin != "" {
		return bin
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(os.Getenv("HOME"), ".local", "share")
	}
	return filepath.Join(data, "inir", "accel", "current", "inir-accel")
}

func capability(bin string, args []string, want string) bool {
	output, err := exec.Command(bin, args...).Output()
	return err == nil && strings.TrimSpace(string(output)) == want
}

// Apply delegates the target list once, including Hub manifests. Fall back
// only for a legacy payload with a legacy binary, never after a writer fails.
func Apply(root string, ids []string, stdout, stderr io.Writer) error {
	if root == "" || len(ids) == 0 {
		return fmt.Errorf("usage: inir theme apply <target-id ...|all>")
	}
	colors := ColorRoot(root)
	bin := AccelPath()
	var cmd *exec.Cmd
	if capability(bin, []string{"apply-targets-native", "--capability"}, "apply-targets-native-v1") {
		cmd = exec.Command(bin, append([]string{"apply-targets-native", colors}, ids...)...)
	} else if filepath.Base(filepath.Dir(colors)) == "scripts" && exists(filepath.Join(colors, "apply-targets.sh")) {
		cmd = exec.Command("bash", append([]string{filepath.Join(colors, "apply-targets.sh")}, ids...)...)
	} else {
		return fmt.Errorf("native theming dispatcher unavailable; repair or update iNiR Accel")
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	return cmd.Run()
}
