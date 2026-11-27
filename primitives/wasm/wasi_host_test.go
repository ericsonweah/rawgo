package wasm

import "testing"

func TestWASIHostCapabilityTableInWasm(t *testing.T) {
	tbl := NewWASICapabilityTable("/guest", false)
	if _, errno := tbl.ValidateSandboxPath(3, "../../etc/shadow", false); errno != 76 {
		t.Fatalf("expected ENOTCAPABLE (76) on path traversal, got %d", errno)
	}
	if errno := tbl.WriteVirtualFile(3, "state/output.json", []byte(`{"ok":true}`)); errno != 0 {
		t.Fatalf("WriteVirtualFile failed with errno=%d", errno)
	}
	got, errno := tbl.ReadVirtualFile(3, "state/output.json")
	if errno != 0 || string(got) != `{"ok":true}` {
		t.Fatalf("ReadVirtualFile mismatch: got %q errno=%d", string(got), errno)
	}
}
