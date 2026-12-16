package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/processtree"
)

// Let the child prove its effective policy and account before sending private input.
func withNativeExtractionStream(ctx context.Context, cmd *exec.Cmd, exchange func(*json.Encoder, *bufio.Scanner) error) error {
	inR, inW, err := os.Pipe()
	if err != nil {
		return errExtractionModel
	}
	defer inW.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		return errExtractionModel
	}
	defer outR.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, io.Discard
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = processtree.Run(run, cmd, time.Second)
		inR.Close()
		outW.Close()
	}()
	defer func() {
		cancel()
		inW.Close()
		outR.Close()
		<-done
	}()
	enc := json.NewEncoder(inW)
	scan := bufio.NewScanner(outR)
	scan.Buffer(make([]byte, 8192), 2<<20)
	return exchange(enc, scan)
}
