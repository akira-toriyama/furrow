package cli

import (
	"errors"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// decimalIntFlags makes every int flag read its value in base 10, as `--batch`
// reads the same fields from JSON. pflag reads base 0, Go's literal syntax:
// `-p 010` set 8, `0x10` 16, `0b11` 3 and `1_000` 1000, and `--value 010` was
// refused as "value 8 is outside 1..5". Now `010` is 10 and the other three are
// "must be an integer", exit 2.
//
// It wraps the values in place, over the whole tree, so a flag added later
// reads the same; refuseEmptyFlags wraps them again, after, so an empty value
// keeps its own answer.
func decimalIntFlags(cmd *cobra.Command) {
	wrap := func(f *pflag.Flag) {
		if f.Value.Type() != "int" {
			return
		}
		says := "must be an integer"
		if f.Name == "priority" { // `--priority high`
			says += "; the lower it is, the higher up in its lane the task stands"
			if cmd.Flags().Lookup("before") != nil {
				says += " (--before <id> and --after <id> place it beside another)"
			}
		}
		f.Value = decimalInt{f.Value, says}
	}
	cmd.Flags().VisitAll(wrap)
	cmd.PersistentFlags().VisitAll(wrap)
	for _, sub := range cmd.Commands() {
		decimalIntFlags(sub)
	}
}

// decimalInt is an int flag's value that takes base 10 alone, and says what it
// takes when it gets something else.
type decimalInt struct {
	pflag.Value
	says string
}

func (v decimalInt) Set(s string) error {
	n, err := strconv.ParseInt(s, 10, strconv.IntSize)
	if err != nil {
		return errors.New(v.says)
	}
	// The digits, not s: pflag's own Set would read a leading 0 as octal.
	return v.Value.Set(strconv.FormatInt(n, 10))
}
