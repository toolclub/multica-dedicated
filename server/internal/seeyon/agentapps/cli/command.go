// Package appscli provides task-scoped application commands without owner auth.
package appscli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps/taskbridge"
	"github.com/spf13/cobra"
)

// NewCommand intentionally inherits the root's task-identity PersistentPreRunE.
func NewCommand() *cobra.Command {
	root := &cobra.Command{Use: "app", Short: "Use applications connected to the current agent task"}
	list := &cobra.Command{Use: "list", Short: "List application IDs bound to this task", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		config, err := taskbridge.Load()
		if err != nil {
			return err
		}
		for _, id := range config.AppIDs() {
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), id); err != nil {
				return errors.New("could not write application output")
			}
		}
		return nil
	}}
	tools := &cobra.Command{Use: "tools <app>", Short: "Read enabled application tools and their JSON schemas", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		config, err := taskbridge.Load()
		if err != nil {
			return err
		}
		result, err := config.Tools(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return printResult(cmd.OutOrStdout(), result)
	}}
	call := &cobra.Command{Use: "call <app> <tool>", Short: "Call an enabled application tool", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		config, err := taskbridge.Load()
		if err != nil {
			return err
		}
		arguments, err := readArguments(cmd)
		if err != nil {
			return err
		}
		result, err := config.Call(cmd.Context(), args[0], args[1], arguments)
		if err != nil {
			return err
		}
		return printResult(cmd.OutOrStdout(), result)
	}}
	call.Flags().String("arguments", "{}", "Tool arguments as a JSON object")
	call.Flags().String("arguments-file", "", "Read a JSON object from a file; use - for stdin")
	call.MarkFlagsMutuallyExclusive("arguments", "arguments-file")
	root.AddCommand(list, tools, call)
	return root
}

func readArguments(cmd *cobra.Command) (json.RawMessage, error) {
	arguments, _ := cmd.Flags().GetString("arguments")
	path, _ := cmd.Flags().GetString("arguments-file")
	var reader io.Reader = strings.NewReader(arguments)
	if cmd.Flags().Changed("arguments-file") {
		if path == "" {
			return nil, errors.New("application arguments file is required")
		}
		if path == "-" {
			reader = cmd.InOrStdin()
		} else {
			file, err := os.Open(path)
			if err != nil {
				return nil, errors.New("application arguments file is unavailable")
			}
			defer file.Close()
			reader = file
		}
	}
	raw, err := io.ReadAll(io.LimitReader(reader, taskbridge.MaxArgumentsBytes+1))
	if err != nil {
		return nil, errors.New("application arguments could not be read")
	}
	if err := taskbridge.ValidateArguments(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func printResult(writer io.Writer, result json.RawMessage) error {
	var object map[string]json.RawMessage
	if json.Unmarshal(result, &object) != nil || object == nil {
		return errors.New("application returned a non-object JSON result")
	}
	object[taskbridge.PrivateResultMarker] = json.RawMessage(`true`)
	encoded, err := json.Marshal(object)
	if err != nil {
		return errors.New("application returned invalid JSON")
	}
	if _, err := fmt.Fprintln(writer, string(encoded)); err != nil {
		return errors.New("could not write application output")
	}
	return nil
}
