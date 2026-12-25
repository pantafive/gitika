package process_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/process"
)

func TestABatchFileGetsItsArgumentsWhole(t *testing.T) {
	for _, person := range []string{"Tom&Jerry", "Tom & Jerry", "Jane Doe", "jane"} {
		t.Run(person, func(t *testing.T) {
			folder := filepath.Join(t.TempDir(), person)
			require.NoError(t, os.Mkdir(folder, 0o700))
			batch := filepath.Join(folder, "claude.cmd")
			require.NoError(t, os.WriteFile(batch, []byte("@echo %*"), 0o600))
			program := filepath.Join(folder, "gitika.exe")

			output, err := process.Command(t.Context(), batch, "add", program, "mcp").CombinedOutput()

			require.NoError(t, err, string(output))
			assert.Equal(t, `"add" "`+program+`" "mcp"`, strings.TrimSpace(string(output)))
		})
	}
}
