package cli

import (
	"flag"
	"strings"
)

type boolFlag interface {
	flag.Value
	IsBoolFlag() bool
}

func isBoolFlag(f *flag.Flag) bool {
	bf, ok := f.Value.(boolFlag)
	return ok && bf.IsBoolFlag()
}

// parseFlagsInterspersed parses flags from args regardless of whether they appear
// before or after positional arguments, returning the remaining positional arguments.
// Scanning stops at "--", after which all remaining tokens are treated as positional.
func parseFlagsInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var flagArgs []string
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			name := arg[1:]
			if strings.HasPrefix(name, "-") {
				name = name[1:]
			}
			if strings.Contains(name, "=") {
				flagArgs = append(flagArgs, arg)
				continue
			}
			f := fs.Lookup(name)
			if f != nil && !isBoolFlag(f) {
				flagArgs = append(flagArgs, arg)
				if i+1 < len(args) {
					i++
					flagArgs = append(flagArgs, args[i])
				}
				continue
			}
			flagArgs = append(flagArgs, arg)
			continue
		}
		positional = append(positional, arg)
	}

	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	positional = append(positional, fs.Args()...)
	return positional, nil
}
