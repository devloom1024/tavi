package mcpclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"testing"
)

type shortReader struct{ r io.Reader }

func (s shortReader) Read(b []byte) (int, error) {
	if len(b) > 3 {
		b = b[:3]
	}
	return s.r.Read(b)
}

func TestIPCReportsSocketDeadlineBeforeContextCancellation(t *testing.T) {
	err := rpcFailure(context.Background(), "call", &os.PathError{Op: "read", Err: os.ErrDeadlineExceeded})
	diagnostic := operationError(err)
	if diagnostic.Code != "TIMEOUT" || diagnostic.Exit != 124 {
		t.Fatalf("socket deadline reported as %v", err)
	}
}

type shortWriter struct{ w io.Writer }

func (s shortWriter) Write(b []byte) (int, error) {
	if len(b) > 7 {
		b = b[:7]
	}
	return s.w.Write(b)
}
func TestIPCFramingHandlesFragmentationAndCoalescing(t *testing.T) {
	var b bytes.Buffer
	one := wireRequest{Version: 1, ID: "one", Args: json.RawMessage(`{"s":"中文"}`)}
	two := wireRequest{Version: 1, ID: "two", Method: "list"}
	if e := writeFrame(shortWriter{&b}, one); e != nil {
		t.Fatal(e)
	}
	if e := writeFrame(&b, two); e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"one", "two"} {
		var got wireRequest
		if e := readFrame(shortReader{&b}, &got); e != nil || got.ID != id {
			t.Fatalf("frame %s: %#v %v", id, got, e)
		}
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], MaxMessage+1)
	if readFrame(bytes.NewReader(size[:]), &one) == nil {
		t.Fatal("oversized frame accepted")
	}
	if readFrame(bytes.NewReader([]byte{0, 1}), &one) == nil {
		t.Fatal("truncated frame accepted")
	}
}
