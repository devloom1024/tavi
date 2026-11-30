package mcpcli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"tavi/internal/i18n"
	"tavi/internal/mcpclient"
)

func TestWorkerTextTranslatesWithoutChangingIdentityOrErrors(t *testing.T) {
	c := &cobra.Command{}
	c.SetContext(i18n.WithTranslator(context.Background(), i18n.Translator{Language: i18n.Chinese}))
	var out bytes.Buffer
	c.SetOut(&out)
	state := mcpclient.State{Name: "No matching workers", ID: "fixed-id", PID: 123, Health: "responsive"}
	printState(c, state)
	if !strings.Contains(out.String(), "No matching workers") || !strings.Contains(out.String(), "状态=可响应") || !strings.Contains(out.String(), "实例=fixed-id") {
		t.Fatal(out.String())
	}
	out.Reset()
	printOperation(c, mcpclient.OperationResult{State: state, Result: "failed", Error: &mcpclient.Error{Code: "WORKER_UNAVAILABLE", Message: "worker connection failed", Exit: 3}})
	if !strings.HasPrefix(out.String(), "失败 No matching workers") || !strings.Contains(out.String(), "WORKER_UNAVAILABLE: worker 连接失败") {
		t.Fatal(out.String())
	}
}
