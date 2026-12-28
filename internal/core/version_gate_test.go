package core

import (
	"strings"
	"testing"
)

// The READ gate refuses a board layout NEWER than the binary. It guards against
// MISREADING such a board — acting as if a field it does not know did not exist;
// the unknown-key passthrough already stops that field from being DESTROYED, and
// preserving is not understanding. Current and older versions read fine.
func TestCheckSchemaVersion(t *testing.T) {
	for _, v := range []int{0, 1, SchemaVersion} {
		if err := CheckSchemaVersion(v); err != nil {
			t.Errorf("CheckSchemaVersion(%d) = %v, want nil", v, err)
		}
	}

	err := CheckSchemaVersion(SchemaVersion + 1)
	if err == nil {
		t.Fatalf("CheckSchemaVersion(%d) = nil, want error", SchemaVersion+1)
	}
	if got := ExitCode(err); got != int(CodeInternal) {
		t.Errorf("exit code = %d, want %d (internal)", got, CodeInternal)
	}
	// CI-agnostic on purpose (core is pure): the fix is stated as "update furrow",
	// not "bump the sync-task-lane.yml pin" — presentation adds any CI specifics.
	if !strings.Contains(err.Error(), "update furrow") {
		t.Errorf("message should tell the agent the fix (update furrow): %q", err.Error())
	}
	if strings.Contains(err.Error(), "sync-task-lane.yml") {
		t.Errorf("core is pure and must not name a CI workflow: %q", err.Error())
	}
	fe := AsError(err)
	if fe == nil || fe.Kind != KindSchemaTooNew {
		t.Fatalf("error id should be \"schema-too-new\", got %+v", fe)
	}
	d, ok := fe.Details.(map[string]any)
	if !ok {
		t.Fatalf("details should be machine-actionable, got %#v", fe.Details)
	}
	if d["board_schema"] != SchemaVersion+1 || d["binary_schema"] != SchemaVersion {
		t.Errorf("details = %#v, want board_schema=%d binary_schema=%d", d, SchemaVersion+1, SchemaVersion)
	}
}

// The WRITE gate is stricter than the read gate, and that asymmetry is the fix
// for the 2026-07-13 outage: a binary writes ONLY a board that already declares
// its exact layout. An older board is read-only until `furrow upgrade`
// deliberately raises it.
func TestCheckWritable(t *testing.T) {
	tests := []struct {
		name     string
		board    int
		wantKind string
		wantExt  Code
	}{
		{"current board writes", SchemaVersion, "", CodeOK},
		{"older board is read-only", SchemaVersion - 1, "schema-upgrade-required", CodeValidation},
		{"newer board refuses, and says so differently", SchemaVersion + 1, "schema-too-new", CodeInternal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckWritable(tt.board)
			if tt.wantKind == "" {
				if err != nil {
					t.Fatalf("CheckWritable(%d) = %v, want nil", tt.board, err)
				}
				return
			}
			fe := AsError(err)
			if fe == nil {
				t.Fatalf("CheckWritable(%d) = %v, want a furrow error", tt.board, err)
			}
			if fe.Kind != tt.wantKind {
				t.Errorf("kind = %q, want %q", fe.Kind, tt.wantKind)
			}
			// The two refusals must be distinguishable by exit code alone: 2 = the
			// BOARD is stale (an explicit command fixes it); 3 = the BINARY is stale.
			if fe.Code != tt.wantExt {
				t.Errorf("exit code = %d, want %d", fe.Code, tt.wantExt)
			}
			d, ok := fe.Details.(map[string]any)
			if !ok || d["board_schema"] != tt.board || d["binary_schema"] != SchemaVersion {
				t.Errorf("details = %#v, want board_schema=%d binary_schema=%d", fe.Details, tt.board, SchemaVersion)
			}
		})
	}
}

// CheckUpgradable is `furrow upgrade`'s floor: the floor itself and everything
// above pass, everything below is schema-too-old — a validation-class refusal
// (exit 2), because the board is what has to change.
func TestCheckUpgradableIsTheFloor(t *testing.T) {
	for _, v := range []int{UpgradeFloor, UpgradeFloor + 1, SchemaVersion} {
		if err := CheckUpgradable(v); err != nil {
			t.Errorf("CheckUpgradable(%d) = %v, want nil", v, err)
		}
	}
	for _, v := range []int{1, UpgradeFloor - 1} {
		fe := AsError(CheckUpgradable(v))
		if fe == nil || fe.Kind != KindSchemaTooOld || fe.Code != CodeValidation {
			t.Errorf("CheckUpgradable(%d) = %+v, want kind %s at exit %d", v, fe, KindSchemaTooOld, CodeValidation)
		}
	}
	if UpgradeFloor >= SchemaVersion {
		t.Errorf("UpgradeFloor %d must be below SchemaVersion %d, or upgrade has nowhere to start from", UpgradeFloor, SchemaVersion)
	}
}

// Shards beside no version (meta.json gone, or without the key) are not an old
// board: no furrow, older or newer, can say what they are. Every gate answers
// meta-missing, exit 2, and none names another furrow release.
func TestNoGateCallsAnUndeclaredLayoutOld(t *testing.T) {
	for name, gate := range map[string]func(int) error{"CheckReadable": CheckReadable, "CheckWritable": CheckWritable, "CheckUpgradable": CheckUpgradable} {
		fe := AsError(gate(0))
		if fe == nil || fe.Kind != KindMetaMissing || fe.Code != CodeValidation || fe.Subject != "meta" || !strings.Contains(fe.Msg, "restore it from git") || strings.Contains(fe.Msg, "release") {
			t.Errorf("%s(0) = %+v, want kind %s, exit 2, asking for meta.json back from git", name, fe, KindMetaMissing)
		}
	}
}
