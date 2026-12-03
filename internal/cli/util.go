package cli

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

func tildePath(p string) string {
	home, err := os.UserHomeDir()
	if err == nil && strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

// confirm asks a yes/no question on the terminal; without a terminal it requires --yes.
func confirm(question string, yes bool) error {
	if yes {
		return nil
	}
	if !interactive() {
		return errs.New(errs.Usage, "confirmation required").WithHint("pass --yes to confirm")
	}
	fmt.Fprintf(os.Stderr, "%s [y/N] ", question)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(line)); a == "y" || a == "yes" {
		return nil
	}
	return errs.New(errs.Cancelled, "cancelled")
}

// boolFlag parses tri-state boolean flags ("", true, false, on, off).
// When changed is true, an empty value is rejected as InvalidInput.
func boolFlag(name, v string, changed bool) (*bool, error) {
	if !changed && v == "" {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "on", "yes", "1":
		t := true
		return &t, nil
	case "false", "off", "no", "0":
		f := false
		return &f, nil
	}
	return nil, errs.New(errs.InvalidInput, "--%s must be on or off", name).WithHint("use --%s on or --%s off", name, name)
}
