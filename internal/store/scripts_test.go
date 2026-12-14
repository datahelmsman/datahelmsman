package store_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/store"
)

func TestHistoryIsPerUserAndConnectionNewestFirstAndDeduplicated(t *testing.T) {
	db := open(t)
	for _, sql := range []string{"SELECT 1", "SELECT 2", "SELECT 1"} {
		if err := db.AddHistory("u1", "c1", sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AddHistory("u2", "c1", "SELECT other"); err != nil {
		t.Fatal(err)
	}
	if err := db.AddHistory("u1", "c2", "SELECT elsewhere"); err != nil {
		t.Fatal(err)
	}
	history, err := db.History("u1", "c1")
	if err != nil || len(history) != 2 || history[0].SQL != "SELECT 1" || history[1].SQL != "SELECT 2" {
		t.Fatalf("history = %+v, %v", history, err)
	}
	if other, _ := db.History("u2", "c1"); len(other) != 1 || other[0].SQL != "SELECT other" {
		t.Errorf("u2 sees %+v", other)
	}
	if err := db.ClearHistory("u1", "c1"); err != nil {
		t.Fatal(err)
	}
	if left, _ := db.History("u1", "c1"); len(left) != 0 {
		t.Errorf("history not cleared: %+v", left)
	}
	if kept, _ := db.History("u1", "c2"); len(kept) != 1 {
		t.Errorf("another connection's history was cleared: %+v", kept)
	}
}

func TestHistoryIsBoundedAndSkipsEmptyAndHugeTexts(t *testing.T) {
	db := open(t)
	for i := 0; i < store.MaxHistory+10; i++ {
		if err := db.AddHistory("u", "c", fmt.Sprintf("SELECT %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	history, _ := db.History("u", "c")
	if len(history) != store.MaxHistory || history[0].SQL != fmt.Sprintf("SELECT %d", store.MaxHistory+9) {
		t.Errorf("len = %d, newest = %q", len(history), history[0].SQL)
	}
	before := len(history)
	_ = db.AddHistory("u", "c", "   ")
	_ = db.AddHistory("u", "c", strings.Repeat("x", store.MaxScriptBytes+1))
	if after, _ := db.History("u", "c"); len(after) != before {
		t.Errorf("empty or huge text was stored: %d -> %d", before, len(after))
	}
}

func TestSavedScriptsReplaceByNameAndValidate(t *testing.T) {
	db := open(t)
	first, err := db.SaveScript("u", "c", " Report ", "SELECT 1")
	if err != nil || first.Name != "Report" {
		t.Fatalf("save = %+v, %v", first, err)
	}
	again, err := db.SaveScript("u", "c", "Report", "SELECT 2")
	if err != nil || again.ID != first.ID {
		t.Fatalf("same name must replace: %+v %v", again, err)
	}
	if _, err := db.SaveScript("u", "c", "alpha", "SELECT 3"); err != nil {
		t.Fatal(err)
	}
	list, _ := db.Scripts("u", "c")
	if len(list) != 2 || list[0].Name != "alpha" || list[1].SQL != "SELECT 2" {
		t.Errorf("scripts = %+v", list)
	}
	for _, bad := range [][2]string{{"", "SELECT 1"}, {"n", " "}, {strings.Repeat("n", store.MaxScriptName+1), "SELECT 1"}, {"n", strings.Repeat("x", store.MaxScriptBytes+1)}} {
		if _, err := db.SaveScript("u", "c", bad[0], bad[1]); !errors.Is(err, store.ErrScriptInvalid) {
			t.Errorf("%q accepted: %v", bad[0], err)
		}
	}
	got, err := db.Script("u", "c", first.ID)
	if err != nil || got.SQL != "SELECT 2" {
		t.Errorf("Script = %+v %v", got, err)
	}
	if _, err := db.Script("intruder", "c", first.ID); !errors.Is(err, store.ErrScriptNotFound) {
		t.Errorf("another user read the script: %v", err)
	}
	if err := db.DeleteScript("u", "c", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Script("u", "c", first.ID); !errors.Is(err, store.ErrScriptNotFound) {
		t.Errorf("deleted script is still there: %v", err)
	}
}

func TestSavedScriptsAreCapped(t *testing.T) {
	db := open(t)
	for i := 0; i < store.MaxSavedScripts; i++ {
		if _, err := db.SaveScript("u", "c", fmt.Sprintf("s%03d", i), "SELECT 1"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.SaveScript("u", "c", "one too many", "SELECT 1"); !errors.Is(err, store.ErrScriptInvalid) {
		t.Errorf("cap not enforced: %v", err)
	}
	if _, err := db.SaveScript("u", "c", "s005", "SELECT 2"); err != nil {
		t.Errorf("replacing at the cap must work: %v", err)
	}
}

func TestScriptsDieWithTheirConnectionAndUser(t *testing.T) {
	db := open(t)
	admin, _ := db.CreateUser(store.User{Email: "a@x.org", CreatedAt: time.Now()})
	user, _ := db.CreateUser(store.User{Email: "b@x.org", CreatedAt: time.Now()})
	conn := store.Connection{ID: "conn1", Owner: admin.ID, Name: "n", URI: "x", CreatedAt: time.Now()}
	if err := db.PutConnection(conn); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{admin.ID, user.ID} {
		_ = db.AddHistory(owner, "conn1", "SELECT 1")
		_, _ = db.SaveScript(owner, "conn1", "s", "SELECT 1")
		_ = db.AddHistory(owner, "conn2", "SELECT 1")
	}
	if err := db.DeleteUser(user.ID); err != nil {
		t.Fatal(err)
	}
	if h, _ := db.History(user.ID, "conn1"); len(h) != 0 {
		t.Error("history of a deleted user remains")
	}
	if s, _ := db.Scripts(user.ID, "conn1"); len(s) != 0 {
		t.Error("scripts of a deleted user remain")
	}
	if h, _ := db.History(admin.ID, "conn1"); len(h) != 1 {
		t.Error("the other user's history was lost")
	}
	if err := db.DeleteConnection("conn1"); err != nil {
		t.Fatal(err)
	}
	if h, _ := db.History(admin.ID, "conn1"); len(h) != 0 {
		t.Error("history of a deleted connection remains")
	}
	if s, _ := db.Scripts(admin.ID, "conn1"); len(s) != 0 {
		t.Error("scripts of a deleted connection remain")
	}
	if h, _ := db.History(admin.ID, "conn2"); len(h) != 1 {
		t.Error("another connection's history was lost")
	}
}
