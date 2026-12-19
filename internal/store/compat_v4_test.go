package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"gorm.io/gorm"

	"github.com/ailelix/AgenTavern/internal/model"
)

func seedTestChat(t *testing.T, s *Store, contents ...string) (*model.Chat, []*model.Message) {
	t.Helper()
	ctx := context.Background()
	ch := &model.Character{Name: "Tester", FirstMes: "Hi"}
	if err := s.CreateCharacter(ctx, ch); err != nil {
		t.Fatalf("CreateCharacter: %v", err)
	}
	chat := &model.Chat{CharacterID: ch.ID, Title: "CompatV4"}
	if err := s.CreateChat(ctx, chat); err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	msgs := make([]*model.Message, 0, len(contents))
	var parentID *uint64
	for i, c := range contents {
		role := "assistant"
		if i%2 == 1 {
			role = "user"
		}
		m := &model.Message{
			ChatID:   chat.ID,
			ParentID: parentID,
			Role:     role,
			Content:  model.LongText(c),
			Status:   "committed",
		}
		if err := s.AppendMessage(ctx, m); err != nil {
			t.Fatalf("AppendMessage %d: %v", i, err)
		}
		msgs = append(msgs, m)
		id := m.ID
		parentID = &id
	}
	reloaded, err := s.GetChat(ctx, chat.ID)
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	return reloaded, msgs
}

func branchContents(t *testing.T, s *Store, leafID uint64) []string {
	t.Helper()
	branch, err := s.Branch(context.Background(), leafID)
	if err != nil {
		t.Fatalf("Branch(%d): %v", leafID, err)
	}
	out := make([]string, len(branch))
	for i, m := range branch {
		out[i] = string(m.Content)
	}
	return out
}

func TestUpdateMessageMetaSyncsSiblings(t *testing.T) {
	ctx := context.Background()
	s, db := openTestStore(t)
	chat, msgs := seedTestChat(t, s, "m0", "m1")

	// Add root sibling (parent_id IS NULL) and floor-1 sibling.
	rootSib := &model.Message{ChatID: chat.ID, ParentID: nil, Role: "assistant", Content: "m0-alt", Status: "committed"}
	if err := db.Create(rootSib).Error; err != nil {
		t.Fatalf("create root sibling: %v", err)
	}
	f1Sib := &model.Message{ChatID: chat.ID, ParentID: &msgs[0].ID, Role: "user", Content: "m1-alt", Status: "committed"}
	if err := db.Create(f1Sib).Error; err != nil {
		t.Fatalf("create floor-1 sibling: %v", err)
	}

	hiddenTrue := true
	hiddenFalse := false
	newContent := model.LongText("m1-edited")
	newExtra := model.LongText(`{"mvu":{"status":"pending"}}`)

	// Sync is_hidden across root floor (parent_id IS NULL).
	gotRoot, err := s.UpdateMessageMeta(ctx, msgs[0].ID, nil, &hiddenTrue, nil)
	if err != nil {
		t.Fatalf("UpdateMessageMeta root: %v", err)
	}
	if !gotRoot.IsHidden {
		t.Fatal("expected root message is_hidden=true")
	}
	gotRootSib, err := s.GetMessage(ctx, rootSib.ID)
	if err != nil || !gotRootSib.IsHidden {
		t.Fatalf("expected root sibling is_hidden=true, got %+v err=%v", gotRootSib, err)
	}

	// Floor 1 must still be unhidden.
	gotF1, _ := s.GetMessage(ctx, msgs[1].ID)
	if gotF1.IsHidden {
		t.Fatal("expected floor-1 message unaffected by root hide")
	}

	// Update content + extra + is_hidden on floor 1; only is_hidden syncs to f1Sib.
	gotF1, err = s.UpdateMessageMeta(ctx, msgs[1].ID, &newContent, &hiddenTrue, &newExtra)
	if err != nil {
		t.Fatalf("UpdateMessageMeta floor-1: %v", err)
	}
	if gotF1.Content != newContent || gotF1.Extra != newExtra || !gotF1.IsHidden {
		t.Fatalf("unexpected updated floor-1 msg: %+v", gotF1)
	}
	gotF1Sib, _ := s.GetMessage(ctx, f1Sib.ID)
	if !gotF1Sib.IsHidden || gotF1Sib.Content != "m1-alt" || gotF1Sib.Extra != "" {
		t.Fatalf("unexpected floor-1 sibling after sync: %+v", gotF1Sib)
	}

	// Unhiding via sibling clears active message too.
	if _, err := s.UpdateMessageMeta(ctx, f1Sib.ID, nil, &hiddenFalse, nil); err != nil {
		t.Fatalf("UpdateMessageMeta unhide via sib: %v", err)
	}
	gotF1, _ = s.GetMessage(ctx, msgs[1].ID)
	if gotF1.IsHidden {
		t.Fatal("expected floor-1 message is_hidden=false after sibling unhide")
	}

	// BranchChat must copy IsHidden and Extra.
	if _, err := s.UpdateMessageMeta(ctx, msgs[1].ID, nil, &hiddenTrue, nil); err != nil {
		t.Fatalf("re-hide floor-1: %v", err)
	}
	branched, err := s.BranchChat(ctx, msgs[1].ID)
	if err != nil {
		t.Fatalf("BranchChat: %v", err)
	}
	brMsgs, err := s.Branch(ctx, *branched.CurrentLeafID)
	if err != nil || len(brMsgs) != 2 {
		t.Fatalf("Branch: len=%d err=%v", len(brMsgs), err)
	}
	if !brMsgs[1].IsHidden || brMsgs[1].Extra != newExtra {
		t.Fatalf("expected BranchChat to copy IsHidden and Extra, got %+v", brMsgs[1])
	}
}

func TestSpliceOutMessages(t *testing.T) {
	cases := []struct {
		name        string
		floors      []int
		staleLeaf   bool
		wantErrIs   error
		wantErr     bool
		wantDeleted []int
		wantBranch  []string
	}{
		{name: "stale leaf conflict", floors: []int{1}, staleLeaf: true, wantErrIs: ErrBranchConflict},
		{name: "reject floor 0", floors: []int{0}, wantErr: true},
		{name: "reject out of range", floors: []int{9}, wantErr: true},
		{name: "splice middle floor", floors: []int{2}, wantDeleted: []int{2}, wantBranch: []string{"m0", "m1", "m3", "m4"}},
		{name: "splice consecutive middle unsorted dupes", floors: []int{2, 2, 1}, wantDeleted: []int{1, 2}, wantBranch: []string{"m0", "m3", "m4"}},
		{name: "splice tail updates leaf", floors: []int{3, 4}, wantDeleted: []int{3, 4}, wantBranch: []string{"m0", "m1", "m2"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, db := openTestStore(t)
			chat, msgs := seedTestChat(t, s, "m0", "m1", "m2", "m3", "m4")

			// Add a swipe sibling on floor 2 that owns a descendant side branch.
			m2Alt := &model.Message{ChatID: chat.ID, ParentID: &msgs[1].ID, Role: "assistant", Content: "m2-alt", Status: "committed"}
			if err := db.Create(m2Alt).Error; err != nil {
				t.Fatalf("create m2Alt: %v", err)
			}
			m2AltChild := &model.Message{ChatID: chat.ID, ParentID: &m2Alt.ID, Role: "user", Content: "m2-alt-child", Status: "committed"}
			if err := db.Create(m2AltChild).Error; err != nil {
				t.Fatalf("create m2AltChild: %v", err)
			}

			// Snapshot owned by m2 and referenced by m3 & m4 (must NOT dangle when floor 2 is deleted).
			snap2 := &model.StateSnapshot{ChatID: chat.ID, MessageID: msgs[2].ID, Data: `{"hp":88}`}
			if err := s.SaveSnapshot(ctx, snap2); err != nil {
				t.Fatalf("SaveSnapshot: %v", err)
			}
			_ = s.UpdateMessageSnapshot(ctx, msgs[2].ID, &snap2.ID)
			_ = s.UpdateMessageSnapshot(ctx, msgs[3].ID, &snap2.ID)
			_ = s.UpdateMessageSnapshot(ctx, msgs[4].ID, &snap2.ID)

			// Memory anchored on m3 (must be invalidated when floor <= 3 is deleted).
			mv3 := &model.MemoryVersion{ChatID: chat.ID, AnchorMessageID: msgs[3].ID, Abstract: "mem3"}
			if err := s.SaveMemoryVersion(ctx, mv3); err != nil {
				t.Fatalf("SaveMemoryVersion: %v", err)
			}
			_ = s.UpdateMessageMemoryVersion(ctx, msgs[3].ID, &mv3.ID)

			// Memory anchored on m0 (non-pending, must survive middle splice).
			mv0 := &model.MemoryVersion{ChatID: chat.ID, AnchorMessageID: msgs[0].ID, Abstract: "mem0"}
			if err := s.SaveMemoryVersion(ctx, mv0); err != nil {
				t.Fatalf("SaveMemoryVersion mv0: %v", err)
			}
			_ = s.UpdateMessageMemoryVersion(ctx, msgs[0].ID, &mv0.ID)

			leafArg := *chat.CurrentLeafID
			if tc.staleLeaf {
				leafArg = msgs[0].ID
			}

			deleted, newLeaf, err := s.SpliceOutMessages(ctx, chat.ID, leafArg, tc.floors)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("expected err %v, got %v", tc.wantErrIs, err)
				}
				return
			}
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("SpliceOutMessages: %v", err)
			}
			if !slices.Equal(deleted, tc.wantDeleted) {
				t.Fatalf("deleted = %v, want %v", deleted, tc.wantDeleted)
			}
			if newLeaf == nil {
				t.Fatal("expected non-nil newLeaf")
			}
			reloadedChat, _ := s.GetChat(ctx, chat.ID)
			if reloadedChat.CurrentLeafID == nil || *reloadedChat.CurrentLeafID != *newLeaf {
				t.Fatalf("chat.CurrentLeafID = %v, want %d", reloadedChat.CurrentLeafID, *newLeaf)
			}
			if got := branchContents(t, s, *newLeaf); !slices.Equal(got, tc.wantBranch) {
				t.Fatalf("branch = %v, want %v", got, tc.wantBranch)
			}

			// Verify floor-2 sibling and its descendant subtree handling when floor 2 was deleted.
			if slices.Contains(tc.wantDeleted, 2) {
				if _, err := s.GetMessage(ctx, m2Alt.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
					t.Fatalf("expected m2Alt deleted, got err=%v", err)
				}
				reloadedChild, err := s.GetMessage(ctx, m2AltChild.ID)
				if err != nil {
					t.Fatalf("expected m2AltChild to survive reparented, err=%v", err)
				}
				expectedParent := msgs[1].ID
				if slices.Contains(tc.wantDeleted, 1) {
					expectedParent = msgs[0].ID
				}
				if reloadedChild.ParentID == nil || *reloadedChild.ParentID != expectedParent {
					t.Fatalf("m2AltChild.ParentID = %v, want %d", reloadedChild.ParentID, expectedParent)
				}
			}

			// Verify snapshot referenced by surviving messages never dangles.
			if slices.Equal(tc.wantDeleted, []int{2}) || slices.Equal(tc.wantDeleted, []int{1, 2}) {
				sn, err := s.GetSnapshotByID(ctx, snap2.ID)
				if err != nil {
					t.Fatalf("expected snap2 to survive when referenced by m3/m4: %v", err)
				}
				if sn.MessageID == msgs[2].ID {
					t.Fatal("expected snap2.MessageID reassigned away from deleted m2")
				}
				if _, err := s.GetMessage(ctx, sn.MessageID); err != nil {
					t.Fatalf("snap2.MessageID=%d does not exist: %v", sn.MessageID, err)
				}
			} else if slices.Equal(tc.wantDeleted, []int{3, 4}) {
				// m2 survived and owns snap2.
				if _, err := s.GetSnapshotByID(ctx, snap2.ID); err != nil {
					t.Fatalf("expected snap2 intact when m2 survives: %v", err)
				}
			}

			// Verify memory anchored on m3 was invalidated and mv0 survived.
			if _, err := s.GetMessage(ctx, msgs[3].ID); err == nil {
				m3, _ := s.GetMessage(ctx, msgs[3].ID)
				if m3.MemoryVersionID != nil {
					t.Fatalf("expected m3 MemoryVersionID cleared, got %v", m3.MemoryVersionID)
				}
			}
			var mv3Count int64
			db.Model(&model.MemoryVersion{}).Where("id = ?", mv3.ID).Count(&mv3Count)
			if mv3Count != 0 {
				t.Fatalf("expected mv3 deleted, count=%d", mv3Count)
			}
			var mv0Count int64
			db.Model(&model.MemoryVersion{}).Where("id = ?", mv0.ID).Count(&mv0Count)
			if mv0Count != 1 {
				t.Fatalf("expected mv0 preserved, count=%d", mv0Count)
			}
		})
	}
}

func TestInsertMessageAt(t *testing.T) {
	ctx := context.Background()
	s, db := openTestStore(t)
	chat, msgs := seedTestChat(t, s, "m0", "m1", "m2")

	// Add a swipe sibling on floor 1 under m0.
	m1Alt := &model.Message{ChatID: chat.ID, ParentID: &msgs[0].ID, Role: "user", Content: "m1-alt", Status: "committed"}
	if err := db.Create(m1Alt).Error; err != nil {
		t.Fatalf("create m1Alt: %v", err)
	}

	// Snapshot on m0 (prefix ancestor).
	snap0 := &model.StateSnapshot{ChatID: chat.ID, MessageID: msgs[0].ID, Data: `{"hp":100}`}
	_ = s.SaveSnapshot(ctx, snap0)
	_ = s.UpdateMessageSnapshot(ctx, msgs[0].ID, &snap0.ID)

	// Memory on m2 (must be invalidated on insert before floor 2).
	mv2 := &model.MemoryVersion{ChatID: chat.ID, AnchorMessageID: msgs[2].ID, Abstract: "mem2"}
	_ = s.SaveMemoryVersion(ctx, mv2)
	_ = s.UpdateMessageMemoryVersion(ctx, msgs[2].ID, &mv2.ID)

	// Validation checks.
	if _, err := s.InsertMessageAt(ctx, chat.ID, msgs[0].ID, 1, &model.Message{Role: "user", Content: "bad"}); !errors.Is(err, ErrBranchConflict) {
		t.Fatalf("expected ErrBranchConflict, got %v", err)
	}
	if _, err := s.InsertMessageAt(ctx, chat.ID, *chat.CurrentLeafID, 0, &model.Message{Role: "user", Content: "bad"}); err == nil {
		t.Fatal("expected error inserting at floor 0")
	}
	if _, err := s.InsertMessageAt(ctx, chat.ID, *chat.CurrentLeafID, 4, &model.Message{Role: "user", Content: "bad"}); err == nil {
		t.Fatal("expected error inserting beyond len(branch)")
	}

	// Insert in the middle at floor 1 (between m0 and the [m1, m1Alt] swipe group).
	origLeaf := *chat.CurrentLeafID
	inserted, err := s.InsertMessageAt(ctx, chat.ID, origLeaf, 1, &model.Message{Role: "system", Content: "inserted-1"})
	if err != nil {
		t.Fatalf("InsertMessageAt middle: %v", err)
	}
	if inserted.StateSnapshotID == nil || *inserted.StateSnapshotID != snap0.ID {
		t.Fatalf("expected inherited snap0=%d, got %v", snap0.ID, inserted.StateSnapshotID)
	}
	reloadedChat, _ := s.GetChat(ctx, chat.ID)
	if *reloadedChat.CurrentLeafID != origLeaf {
		t.Fatalf("expected CurrentLeafID unchanged (%d), got %d", origLeaf, *reloadedChat.CurrentLeafID)
	}
	if got := branchContents(t, s, origLeaf); !slices.Equal(got, []string{"m0", "inserted-1", "m1", "m2"}) {
		t.Fatalf("unexpected branch after middle insert: %v", got)
	}
	// Both m1 and m1Alt must now be children of inserted!
	kids, err := s.Children(ctx, &inserted.ID, chat.ID)
	if err != nil || len(kids) != 2 || kids[0].ID != msgs[1].ID || kids[1].ID != m1Alt.ID {
		t.Fatalf("expected swipe group [m1, m1Alt] intact under inserted, got %+v err=%v", kids, err)
	}
	// Memory at m2 invalidated.
	m2Reloaded, _ := s.GetMessage(ctx, msgs[2].ID)
	if m2Reloaded.MemoryVersionID != nil {
		t.Fatalf("expected m2 memory invalidated, got %v", m2Reloaded.MemoryVersionID)
	}

	// Append at end (floor == len(branch) == 4).
	tail, err := s.InsertMessageAt(ctx, chat.ID, origLeaf, 4, &model.Message{Role: "user", Content: "tail-4"})
	if err != nil {
		t.Fatalf("InsertMessageAt tail: %v", err)
	}
	reloadedChat, _ = s.GetChat(ctx, chat.ID)
	if *reloadedChat.CurrentLeafID != tail.ID {
		t.Fatalf("expected CurrentLeafID updated to tail %d, got %d", tail.ID, *reloadedChat.CurrentLeafID)
	}
	if tail.StateSnapshotID == nil || *tail.StateSnapshotID != snap0.ID {
		t.Fatalf("expected tail to inherit snap0=%d, got %v", snap0.ID, tail.StateSnapshotID)
	}
	if got := branchContents(t, s, tail.ID); !slices.Equal(got, []string{"m0", "inserted-1", "m1", "m2", "tail-4"}) {
		t.Fatalf("unexpected branch after tail insert: %v", got)
	}
}

func TestRotateMessages(t *testing.T) {
	ctx := context.Background()
	s, db := openTestStore(t)
	chat, msgs := seedTestChat(t, s, "m0", "m1", "m2", "m3", "m4")

	// Add swipe siblings and distinct per-message metadata + snapshot + AgentRun.
	siblings := make(map[int]*model.Message)
	for i := 1; i <= 4; i++ {
		sib := &model.Message{
			ChatID:   chat.ID,
			ParentID: &msgs[i-1].ID,
			Role:     msgs[i].Role,
			Content:  model.LongText(string(msgs[i].Content) + "-alt"),
			Status:   "committed",
		}
		if err := db.Create(sib).Error; err != nil {
			t.Fatalf("create sib %d: %v", i, err)
		}
		siblings[i] = sib

		snap := &model.StateSnapshot{ChatID: chat.ID, MessageID: msgs[i].ID, Data: model.LongText(`{"f":` + string(rune('0'+i)) + `}`)}
		_ = s.SaveSnapshot(ctx, snap)
		_ = s.UpdateMessageSnapshot(ctx, msgs[i].ID, &snap.ID)
		msgs[i].StateSnapshotID = &snap.ID
		_ = db.Model(&model.Message{}).Where("id = ?", msgs[i].ID).Updates(map[string]any{
			"compat_vars": model.LongText(`{"v":` + string(rune('0'+i)) + `}`),
			"extra":       model.LongText(`{"e":` + string(rune('0'+i)) + `}`),
		}).Error
		_ = s.CreateAgentRun(ctx, &model.AgentRun{ChatID: chat.ID, MessageID: &msgs[i].ID, Kind: "turn", Status: "done"})
	}

	mv3 := &model.MemoryVersion{ChatID: chat.ID, AnchorMessageID: msgs[3].ID, Abstract: "mem3"}
	_ = s.SaveMemoryVersion(ctx, mv3)
	_ = s.UpdateMessageMemoryVersion(ctx, msgs[3].ID, &mv3.ID)

	leaf := *chat.CurrentLeafID
	// Error cases.
	if _, err := s.RotateMessages(ctx, chat.ID, msgs[0].ID, 1, 2, 4); !errors.Is(err, ErrBranchConflict) {
		t.Fatalf("expected ErrBranchConflict, got %v", err)
	}
	for _, r := range [][3]int{{0, 1, 3}, {2, 2, 4}, {1, 4, 4}, {1, 3, 6}} {
		if _, err := s.RotateMessages(ctx, chat.ID, leaf, r[0], r[1], r[2]); err == nil {
			t.Fatalf("expected error for invalid range %v", r)
		}
	}

	// Middle rotate [1, 2, 4): [m0, m1, m2, m3, m4] -> [m0, m2, m3, m1, m4].
	newLeaf, err := s.RotateMessages(ctx, chat.ID, leaf, 1, 2, 4)
	if err != nil {
		t.Fatalf("RotateMessages middle: %v", err)
	}
	if newLeaf != leaf {
		t.Fatalf("expected leaf unchanged (%d), got %d", leaf, newLeaf)
	}
	wantBranch := []string{"m0", "m2", "m3", "m1", "m4"}
	if got := branchContents(t, s, newLeaf); !slices.Equal(got, wantBranch) {
		t.Fatalf("after middle rotate branch = %v, want %v", got, wantBranch)
	}
	// Verify swipe groups stayed attached to each rotated floor.
	checkChildren := func(parent uint64, wantIDs ...uint64) {
		t.Helper()
		kids, err := s.Children(ctx, &parent, chat.ID)
		if err != nil {
			t.Fatalf("Children(%d): %v", parent, err)
		}
		got := make([]uint64, len(kids))
		for i, k := range kids {
			got[i] = k.ID
		}
		if !slices.Equal(got, wantIDs) {
			t.Fatalf("Children(%d) = %v, want %v", parent, got, wantIDs)
		}
	}
	checkChildren(msgs[0].ID, msgs[2].ID, siblings[2].ID)
	checkChildren(msgs[2].ID, msgs[3].ID, siblings[3].ID)
	checkChildren(msgs[3].ID, msgs[1].ID, siblings[1].ID)
	checkChildren(msgs[1].ID, msgs[4].ID, siblings[4].ID)

	// Verify IDs, StateSnapshotID, CompatVars, Extra, and AgentRun associations remained intact.
	m1After, _ := s.GetMessage(ctx, msgs[1].ID)
	if m1After.Content != "m1" || m1After.StateSnapshotID == nil || *m1After.StateSnapshotID != *msgs[1].StateSnapshotID ||
		m1After.CompatVars != `{"v":1}` || m1After.Extra != `{"e":1}` {
		t.Fatalf("m1 metadata corrupted by rotate: %+v", m1After)
	}
	var runCnt int64
	db.Model(&model.AgentRun{}).Where("message_id = ?", msgs[1].ID).Count(&runCnt)
	if runCnt != 1 {
		t.Fatalf("expected AgentRun still bound to m1, count=%d", runCnt)
	}
	// Memory anchored at m3 invalidated.
	m3After, _ := s.GetMessage(ctx, msgs[3].ID)
	if m3After.MemoryVersionID != nil {
		t.Fatalf("expected m3 memory invalidated after rotate, got %v", m3After.MemoryVersionID)
	}

	// Tail rotate [1, 3, 5) on [m0, m2, m3, m1, m4] -> [m0, m1, m4, m2, m3], new leaf = m3.
	tailLeaf, err := s.RotateMessages(ctx, chat.ID, newLeaf, 1, 3, 5)
	if err != nil {
		t.Fatalf("RotateMessages tail: %v", err)
	}
	if tailLeaf != msgs[3].ID {
		t.Fatalf("expected tailLeaf=%d (m3), got %d", msgs[3].ID, tailLeaf)
	}
	reloadedChat, _ := s.GetChat(ctx, chat.ID)
	if *reloadedChat.CurrentLeafID != tailLeaf {
		t.Fatalf("expected chat.CurrentLeafID=%d, got %d", tailLeaf, *reloadedChat.CurrentLeafID)
	}
	if got := branchContents(t, s, tailLeaf); !slices.Equal(got, []string{"m0", "m1", "m4", "m2", "m3"}) {
		t.Fatalf("after tail rotate branch = %v", got)
	}
}

func TestResourceHelpersV4(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	// CreateCharacter with V3 fields & FindCharacterByName picks smallest ID.
	ts := int64(1730000000)
	c1 := &model.Character{
		Name:               "DupName",
		Nickname:           "Nick1",
		Creator:            "Author",
		CharacterVersion:   "2.0",
		GroupOnlyGreetings: []string{"hi group"},
		SourceURLs:         []string{"https://example.com"},
		AssetsJSON:         `[{"name":"main"}]`,
		CreationDate:       &ts,
		ModificationDate:   &ts,
		SpecVersion:        "3.0",
	}
	c2 := &model.Character{Name: "DupName", Nickname: "Nick2"}
	if err := s.CreateCharacter(ctx, c1); err != nil {
		t.Fatalf("CreateCharacter c1: %v", err)
	}
	if err := s.CreateCharacter(ctx, c2); err != nil {
		t.Fatalf("CreateCharacter c2: %v", err)
	}
	foundChar, err := s.FindCharacterByName(ctx, "DupName")
	if err != nil || foundChar.ID != c1.ID || foundChar.Nickname != "Nick1" || foundChar.SpecVersion != "3.0" ||
		len(foundChar.SourceURLs) != 1 || foundChar.CreationDate == nil || *foundChar.CreationDate != ts {
		t.Fatalf("unexpected FindCharacterByName result: %+v err=%v", foundChar, err)
	}

	// ReplaceCardScripts replaces atomically and errors on missing character.
	if err := s.ReplaceCardScripts(ctx, 999999, nil); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected ErrRecordNotFound for missing char, got %v", err)
	}
	if err := s.ReplaceCardScripts(ctx, c1.ID, []model.CardScript{{Name: "old", Content: "1", Enabled: true}}); err != nil {
		t.Fatalf("initial ReplaceCardScripts: %v", err)
	}
	if err := s.ReplaceCardScripts(ctx, c1.ID, []model.CardScript{
		{ID: 777, Name: "new-a", Content: "a", Enabled: true},
		{ID: 888, Name: "new-b", Content: "b", Enabled: false},
	}); err != nil {
		t.Fatalf("second ReplaceCardScripts: %v", err)
	}
	scripts, err := s.ListCardScriptsWithContent(ctx, c1.ID)
	if err != nil || len(scripts) != 2 || scripts[0].Name != "new-a" || scripts[1].Name != "new-b" {
		t.Fatalf("unexpected card scripts: %+v err=%v", scripts, err)
	}

	// ReplaceRegexScripts only touches matching (scope, ownerID).
	if err := s.CreateRegexScript(ctx, &model.RegexScript{Scope: "character", OwnerID: c1.ID, Name: "keep"}); err != nil {
		t.Fatalf("CreateRegexScript keep: %v", err)
	}
	if err := s.ReplaceRegexScripts(ctx, "global", 0, []model.RegexScript{{Name: "g-old"}}); err != nil {
		t.Fatalf("ReplaceRegexScripts g-old: %v", err)
	}
	if err := s.ReplaceRegexScripts(ctx, "global", 0, []model.RegexScript{{ID: 555, Name: "g-new", Order: 1}}); err != nil {
		t.Fatalf("ReplaceRegexScripts g-new: %v", err)
	}
	gList, _ := s.ListRegexScripts(ctx, "global", 0)
	if len(gList) != 1 || gList[0].Name != "g-new" {
		t.Fatalf("unexpected global regexes: %+v", gList)
	}
	cList, _ := s.ListRegexScripts(ctx, "character", c1.ID)
	if len(cList) != 1 || cList[0].Name != "keep" {
		t.Fatalf("expected character regex untouched, got %+v", cList)
	}

	// UpdatePresetRaw, RenamePreset, FindWritingPresetByName (ignores background, picks smallest ID).
	bgPreset := &model.Preset{Name: "SharedName", Kind: "background"}
	w1 := &model.Preset{Name: "SharedName", Kind: "writing", RawJSON: `{"v":1}`}
	w2 := &model.Preset{Name: "SharedName", Kind: "writing", RawJSON: `{"v":2}`}
	_ = s.CreatePreset(ctx, bgPreset, nil, nil)
	_ = s.CreatePreset(ctx, w1, nil, nil)
	_ = s.CreatePreset(ctx, w2, nil, nil)
	foundPreset, err := s.FindWritingPresetByName(ctx, "SharedName")
	if err != nil || foundPreset.ID != w1.ID {
		t.Fatalf("expected w1 (%d), got %+v err=%v", w1.ID, foundPreset, err)
	}
	if err := s.UpdatePresetRaw(ctx, w1.ID, `{"v":10}`); err != nil {
		t.Fatalf("UpdatePresetRaw: %v", err)
	}
	if err := s.RenamePreset(ctx, w1.ID, "RenamedPreset"); err != nil {
		t.Fatalf("RenamePreset: %v", err)
	}
	reloadedPreset, err := s.GetPreset(ctx, w1.ID)
	if err != nil || reloadedPreset.Name != "RenamedPreset" || reloadedPreset.RawJSON != `{"v":10}` {
		t.Fatalf("unexpected preset after update/rename: %+v err=%v", reloadedPreset, err)
	}
	if err := s.UpdatePresetRaw(ctx, 999999, `{}`); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected ErrRecordNotFound on UpdatePresetRaw, got %v", err)
	}
	if err := s.RenamePreset(ctx, 999999, "X"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected ErrRecordNotFound on RenamePreset, got %v", err)
	}
}
