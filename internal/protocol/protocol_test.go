package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestEncodeAndFrameRoundTrip(t *testing.T) {
	frame := Frame{
		Type: TypeCtl,
		Op:   OpPair,
		Env:  "box1",
		Data: json.RawMessage(`{"label":"iPhone"}`),
	}
	line, err := Encode(frame)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if strings.Contains(string(line), "\n") {
		t.Fatalf("encoded frame must be a single line: %q", line)
	}
	var decoded Frame
	if err := json.Unmarshal(line, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded.Type != TypeCtl || decoded.Op != OpPair || decoded.Env != "box1" {
		t.Fatalf("decoded frame = %+v", decoded)
	}
	var req PairRequest
	if err := json.Unmarshal(decoded.Data, &req); err != nil || req.Label != "iPhone" {
		t.Fatalf("decoded request = %+v, err=%v", req, err)
	}
}

func TestEncodeRejectsOversizedPayload(t *testing.T) {
	huge := Frame{
		Type: TypeCtl,
		Op:   OpSync,
		Data: json.RawMessage(`"` + strings.Repeat("x", MaxControlBytes+16) + `"`),
	}
	if _, err := Encode(huge); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge, got %v", err)
	}
}

func TestResponseErrorShape(t *testing.T) {
	line, err := Encode(Response{OK: false, Error: "boom"})
	if err != nil {
		t.Fatal(err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.Error != "boom" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestModeConstants(t *testing.T) {
	if ModeManaged != "managed" || ModeAttach != "attach" {
		t.Fatalf("mode constants changed: %q %q", ModeManaged, ModeAttach)
	}
}
