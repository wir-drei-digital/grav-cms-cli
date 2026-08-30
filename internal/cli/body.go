package cli

import (
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wir-drei-digital/grav-cms-cli/internal/api"
)

// maxJSONBody caps --data so a mistaken `--data @/dev/urandom` fails locally
// instead of streaming megabytes at the API.
const maxJSONBody = 20 << 20

// readJSONBody resolves --data: "-" reads stdin, "@path" reads a file, anything
// else is the literal body. Returns (nil, nil) when --data was not given.
func (a *app) readJSONBody(cmd *cobra.Command) ([]byte, error) {
	val, _ := cmd.Flags().GetString("data")
	if val == "" {
		return nil, nil
	}
	var raw []byte
	var err error
	switch {
	case val == "-":
		raw, err = io.ReadAll(io.LimitReader(a.stdin, maxJSONBody+1))
	case strings.HasPrefix(val, "@"):
		raw, err = os.ReadFile(val[1:])
	default:
		raw = []byte(val)
	}
	if err != nil {
		return nil, api.Usagef("reading --data: %v", err)
	}
	if len(raw) > maxJSONBody {
		return nil, api.Usagef("--data exceeds the 20MB limit")
	}
	if !json.Valid(raw) {
		return nil, api.Usagef("--data is not valid JSON")
	}
	return raw, nil
}
