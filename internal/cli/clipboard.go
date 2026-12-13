package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

type clipboardCmd struct {
	name string
	args []string
}

var (
	clipboardGOOS     = func() string { return runtime.GOOS }
	clipboardGetenv   = os.Getenv
	clipboardLookPath = exec.LookPath
	clipboardRun      = func(name string, args []string, input string) error {
		cmd := exec.Command(name, args...)
		cmd.Stdin = strings.NewReader(input)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			errMsg := strings.TrimSpace(stderr.String())
			if errMsg != "" {
				return fmt.Errorf("%s failed: %s (%w)", name, errMsg, err)
			}
			return fmt.Errorf("%s failed: %w", name, err)
		}
		return nil
	}
)

func clipboardCandidates(goos string, waylandDisplay string) []clipboardCmd {
	switch goos {
	case "darwin":
		return []clipboardCmd{
			{name: "pbcopy"},
		}
	case "windows":
		return []clipboardCmd{
			{name: "clip.exe"},
		}
	default:
		wl := clipboardCmd{name: "wl-copy"}
		xclip := clipboardCmd{name: "xclip", args: []string{"-selection", "clipboard"}}
		xsel := clipboardCmd{name: "xsel", args: []string{"--clipboard", "--input"}}
		if strings.TrimSpace(waylandDisplay) != "" {
			return []clipboardCmd{wl, xclip, xsel}
		}
		return []clipboardCmd{xclip, xsel, wl}
	}
}

// copyToClipboard copies text to the system clipboard using zero-CGO OS utilities.
func copyToClipboard(text string) error {
	goos := clipboardGOOS()
	candidates := clipboardCandidates(goos, clipboardGetenv("WAYLAND_DISPLAY"))

	var tried []string
	for _, c := range candidates {
		tried = append(tried, c.name)
		if _, err := clipboardLookPath(c.name); err != nil {
			continue
		}
		return clipboardRun(c.name, c.args, text)
	}

	return fmt.Errorf("clipboard copy unavailable on %s: none of [%s] were found in PATH; install a clipboard utility or use -o/--output instead",
		goos, strings.Join(tried, ", "))
}
