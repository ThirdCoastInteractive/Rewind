package video_api

import (
	"testing"

	"thirdcoast.systems/rewind/cmd/web/handlers/common"
)

func TestApplyLibraryScope(t *testing.T) {
	const userID = "4fc03817-ff4b-4232-8f65-b888e0911443"

	live := &videosListSignals{Scope: "mine"}
	if err := applyLibraryScope(live, userID, true); err != nil {
		t.Fatal(err)
	}
	if live.Scope != "all" || live.mineUserID.Valid {
		t.Fatalf("live scope=%s mine=%v", live.Scope, live.mineUserID.Valid)
	}
	if !live.libraryUserID.Valid {
		t.Fatal("live library user was cleared")
	}

	oss := &videosListSignals{}
	if err := applyLibraryScope(oss, userID, false); err != nil {
		t.Fatal(err)
	}
	if oss.Scope != "mine" || !oss.mineUserID.Valid {
		t.Fatalf("oss scope=%s mine=%v", oss.Scope, oss.mineUserID.Valid)
	}

	shared := &videosListSignals{Scope: "all"}
	if err := applyLibraryScope(shared, userID, false); err != nil {
		t.Fatal(err)
	}
	if shared.Scope != "all" || shared.mineUserID.Valid {
		t.Fatalf("shared scope=%s mine=%v", shared.Scope, shared.mineUserID.Valid)
	}

	if err := applyLibraryScope(&videosListSignals{}, "not-a-user", false); err == nil {
		t.Fatal("oss mine with a bad user id should fail")
	}
}

func TestNewUserWithNoVideosLandsOnShared(t *testing.T) {
	scope, persist := common.ResolveLibraryScope("", "", true, false)
	if scope != "all" || persist {
		t.Fatalf("new empty mine scope=%s persist=%v", scope, persist)
	}
}

func TestChoosingMinePersistsAcrossReloads(t *testing.T) {
	scope, persist := common.ResolveLibraryScope("mine", "", true, false)
	if scope != "mine" || !persist {
		t.Fatalf("choose scope=%s persist=%v", scope, persist)
	}
	scope, persist = common.ResolveLibraryScope("", scope, true, false)
	if scope != "mine" || persist {
		t.Fatalf("reload scope=%s persist=%v", scope, persist)
	}
}

func TestVideosScopeChoiceUsesTheSavedPreference(t *testing.T) {
	scope, persist := common.ResolveLibraryScope("", "all", false, false)
	if scope != "all" || persist {
		t.Fatalf("remembered shared scope=%s persist=%v", scope, persist)
	}
	scope, persist = common.ResolveLibraryScope("", "", false, false)
	if scope != "mine" || persist {
		t.Fatalf("owned library scope=%s persist=%v", scope, persist)
	}
}
