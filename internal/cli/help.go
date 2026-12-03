package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/anandrajaram21/wp-fast/internal/output"
)

func installHelp(root *cobra.Command) {
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		renderHelp(cmd)
	})
	root.SetUsageFunc(func(cmd *cobra.Command) error {
		renderUsage(cmd)
		return nil
	})
}

func renderHelp(cmd *cobra.Command) {
	w := cmd.OutOrStdout()
	st := output.StyleFor(w)
	desc := strings.TrimSpace(cmd.Long)
	if desc == "" {
		desc = strings.TrimSpace(cmd.Short)
	}
	if cmd == cmd.Root() && st.Color {
		fmt.Fprintf(w, "%s %s %s\n\n", st.BoldCyan("wpf"), st.Dim("·"), st.Bold(cmd.Short))
	}
	if desc != "" {
		fmt.Fprintln(w, desc)
		fmt.Fprintln(w)
	}
	renderUsage(cmd)
}

func renderUsage(cmd *cobra.Command) {
	w := cmd.OutOrStdout()
	st := output.StyleFor(w)
	heading := func(title string) {
		fmt.Fprintln(w, st.BoldCyan(title))
	}

	heading("Usage:")
	if cmd.Runnable() {
		fmt.Fprintf(w, "  %s\n", cmd.UseLine())
	}
	if cmd.HasAvailableSubCommands() {
		fmt.Fprintf(w, "  %s [command]\n", cmd.CommandPath())
	}

	if len(cmd.Aliases) > 0 {
		fmt.Fprintln(w)
		heading("Aliases:")
		fmt.Fprintf(w, "  %s\n", cmd.NameAndAliases())
	}

	if cmd.HasExample() {
		fmt.Fprintln(w)
		heading("Examples:")
		fmt.Fprintln(w, cmd.Example)
	}

	if cmd.HasAvailableSubCommands() {
		cmds := cmd.Commands()
		if len(cmd.Groups()) == 0 {
			fmt.Fprintln(w)
			heading("Available Commands:")
			renderCommandList(w, st, cmds, "", true)
		} else {
			for _, g := range cmd.Groups() {
				fmt.Fprintln(w)
				heading(g.Title)
				renderCommandList(w, st, cmds, g.ID, false)
			}
			if !cmd.AllChildCommandsHaveGroup() {
				fmt.Fprintln(w)
				heading("Additional Commands:")
				renderCommandList(w, st, cmds, "", false)
			}
		}
	}

	if cmd.HasAvailableLocalFlags() {
		fmt.Fprintln(w)
		heading("Flags:")
		fmt.Fprint(w, cmd.LocalFlags().FlagUsages())
	}

	if cmd.HasAvailableInheritedFlags() {
		fmt.Fprintln(w)
		heading("Global Flags:")
		fmt.Fprint(w, cmd.InheritedFlags().FlagUsages())
	}

	if cmd.HasAvailableSubCommands() {
		fmt.Fprintf(w, "\n%s\n", st.Dim(fmt.Sprintf("Use %q for more information about a command.", cmd.CommandPath()+" [command] --help")))
	}
}

func renderCommandList(w io.Writer, st output.Style, cmds []*cobra.Command, groupID string, all bool) {
	width := 0
	var visible []*cobra.Command
	for _, c := range cmds {
		if !c.IsAvailableCommand() && !c.IsAdditionalHelpTopicCommand() {
			continue
		}
		if !all && c.GroupID != groupID {
			continue
		}
		visible = append(visible, c)
		if n := len(c.Name()); n > width {
			width = n
		}
	}
	if width < 11 {
		width = 11
	}
	for _, c := range visible {
		pad := strings.Repeat(" ", width-len(c.Name()))
		fmt.Fprintf(w, "  %s%s  %s\n", st.Bold(c.Name()), pad, c.Short)
	}
}
