package workflowcli

import (
	"encoding/hex"
	"fmt"

	"github.com/spf13/cobra"
)

func frozenReceiptCommand(deps Dependencies) *cobra.Command {
	cmd := &cobra.Command{Use: "receipt <id>", Short: "Read one acceptance receipt from the calling task's frozen workflow snapshot", Args: cobra.ExactArgs(1)}
	key := cmd.Flags().String("key", "", "Receipt key from the workflow handoff")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if b, err := hex.DecodeString(*key); err != nil || len(b) != 32 {
			return fmt.Errorf("--key requires the acceptance_receipt from this task's handoff")
		}
		return read(cmd, deps, args[0], "/execution?receipt="+*key)
	}
	return cmd
}
