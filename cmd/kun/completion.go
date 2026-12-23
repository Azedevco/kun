package main

import (
	"context"
	"fmt"
	"strings"
)

func completion(_ context.Context, c *cli) error {
	shell := ""
	if len(c.args) > 0 {
		shell = c.args[0]
	}
	var s string
	switch shell {
	case "bash":
		s = bashCompletion()
	case "zsh":
		s = zshCompletion()
	case "fish":
		s = fishCompletion()
	default:
		return failf(exitUsage, "kun completion bash|zsh|fish")
	}
	c.add("script", s)
	c.say("%s", strings.TrimSuffix(s, "\n"))
	return nil
}

func (c *command) argWords() []string {
	switch c.name {
	case "emulator":
		return []string{"list", "start", "stop"}
	case "completion":
		return []string{"bash", "zsh", "fish"}
	case "help":
		var n []string
		for _, x := range table {
			n = append(n, x.name)
		}
		return n
	}
	return nil
}

func (c *command) completes() (flags []string, values map[string][]string) {
	values = map[string][]string{}
	if c.name == "lsp" {
		return nil, values
	}
	for _, f := range c.helpFlags() {
		flags = append(flags, "--"+f.name)
		if f.value != "" {
			values["--"+f.name] = f.values
		}
	}
	return append(flags, "--help"), values
}

func bashCompletion() string {
	var names []string
	var b strings.Builder
	for _, c := range table {
		names = append(names, c.name)
	}
	fmt.Fprintf(&b, `# bash completion for kun: kun completion bash
_kun() {
    local cur=${COMP_WORDS[COMP_CWORD]} prev=${COMP_WORDS[COMP_CWORD-1]} cmd="" i
    COMPREPLY=()
    for ((i = 1; i < COMP_CWORD; i++)); do
        case ${COMP_WORDS[i]} in
        %s) cmd=${COMP_WORDS[i]}; break ;;
        esac
    done
    local flags="" words=""
    case $cmd in
    "") words="%s" ;;
`, strings.Join(names, "|"), strings.Join(names, " "))
	for _, c := range table {
		flags, _ := c.completes()
		fmt.Fprintf(&b, "    %s) flags=%q; words=%q ;;\n", c.name, strings.Join(flags, " "), strings.Join(c.argWords(), " "))
	}
	b.WriteString("    esac\n    case $cmd$prev in\n")
	for _, c := range table {
		_, values := c.completes()
		for _, f := range c.helpFlags() {
			if v, ok := values["--"+f.name]; ok && len(v) > 0 {
				fmt.Fprintf(&b, "    %s--%s) COMPREPLY=($(compgen -W %q -- \"$cur\")); return ;;\n", c.name, f.name, strings.Join(v, " "))
			}
		}
	}
	b.WriteString(`    esac
    if [[ $cur == -* ]]; then
        COMPREPLY=($(compgen -W "$flags" -- "$cur"))
        return
    fi
    COMPREPLY=($(compgen -W "$words" -- "$cur"))
}
complete -o default -F _kun kun
`)
	return b.String()
}

// zshText quotes for '...[text]' in _arguments and for 'name:text' in _describe.
func zshText(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return strings.NewReplacer(`'`, `'\''`, `[`, `\[`, `]`, `\]`, `:`, `\:`).Replace(s)
}

func zshCompletion() string {
	var b strings.Builder
	b.WriteString("#compdef kun\n# zsh completion for kun: kun completion zsh\n_kun() {\n  local -a commands\n  commands=(\n")
	for _, c := range table {
		fmt.Fprintf(&b, "    '%s:%s'\n", c.name, zshText(c.short))
	}
	b.WriteString("  )\n  if (( CURRENT == 2 )); then\n    _describe command commands\n    _files -/\n    return\n  fi\n  local cmd=$words[2]\n  shift words\n  (( CURRENT-- ))\n  case $cmd in\n")
	for _, c := range table {
		fmt.Fprintf(&b, "  %s)\n    _arguments", c.name)
		if c.name != "lsp" {
			for _, f := range c.helpFlags() {
				fmt.Fprintf(&b, " \\\n      '--%s[%s]", f.name, zshText(f.help))
				if f.value != "" {
					action := " "
					if len(f.values) > 0 {
						action = "(" + strings.Join(f.values, " ") + ")"
					} else if f.value == "DIR" {
						action = "_files -/"
					}
					fmt.Fprintf(&b, ":%s:%s", strings.ToLower(f.value), action)
				}
				b.WriteString("'")
			}
		}
		if w := c.argWords(); w != nil {
			fmt.Fprintf(&b, " \\\n      '1: :(%s)'", strings.Join(w, " "))
		} else if c.maxArgs != 0 {
			b.WriteString(" \\\n      '*:file:_files'")
		}
		b.WriteString("\n    ;;\n")
	}
	b.WriteString("  esac\n}\nif [[ $funcstack[1] == _kun ]]; then _kun \"$@\"; else compdef _kun kun; fi\n")
	return b.String()
}

func fishText(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func fishCompletion() string {
	var b strings.Builder
	b.WriteString("# fish completion for kun: kun completion fish\n")
	for _, c := range table {
		fmt.Fprintf(&b, "complete -c kun -n __fish_use_subcommand -a %s -d %s\n", c.name, fishText(c.short))
	}
	for _, c := range table {
		in := fmt.Sprintf("complete -c kun -n '__fish_seen_subcommand_from %s'", c.name)
		if c.name != "lsp" {
			for _, f := range c.helpFlags() {
				fmt.Fprintf(&b, "%s -l %s", in, f.name)
				if f.value != "" {
					b.WriteString(" -r")
				}
				if len(f.values) > 0 {
					fmt.Fprintf(&b, " -f -a '%s'", strings.Join(f.values, " "))
				}
				fmt.Fprintf(&b, " -d %s\n", fishText(f.help))
			}
		}
		if w := c.argWords(); w != nil {
			fmt.Fprintf(&b, "%s -f -a '%s'\n", in, strings.Join(w, " "))
		}
	}
	return b.String()
}
