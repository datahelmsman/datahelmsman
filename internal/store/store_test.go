package store_test

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/store"
)

func open(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestFirstUserIsAdminOthersArePending(t *testing.T) {
	db := open(t)
	first, err := db.CreateUser(store.User{Email: "a@x.org", CreatedAt: time.Now()})
	if err != nil || first.Role != store.RoleAdmin || first.Status != store.StatusActive {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := db.CreateUser(store.User{Email: "b@x.org", CreatedAt: time.Now()})
	if err != nil || second.Role != store.RoleUser || second.Status != store.StatusPending {
		t.Fatalf("second = %+v, %v", second, err)
	}
}

func TestEmailIsUniqueCaseInsensitively(t *testing.T) {
	db := open(t)
	if _, err := db.CreateUser(store.User{Email: "A@x.org"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateUser(store.User{Email: "a@X.org"}); !errors.Is(err, store.ErrEmailTaken) {
		t.Errorf("err = %v", err)
	}
	if user, err := db.UserByEmail("a@x.ORG"); err != nil || user.Email != "A@x.org" {
		t.Errorf("lookup = %+v, %v", user, err)
	}
	if _, err := db.UserByEmail("nobody@x.org"); !errors.Is(err, store.ErrUserNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestOnlyOneConcurrentFirstRegistrationBecomesAdmin(t *testing.T) {
	db := open(t)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = db.CreateUser(store.User{Email: string(rune('a'+i)) + "@x.org"})
		}()
	}
	wg.Wait()
	users, _ := db.Users()
	admins := 0
	for _, user := range users {
		if user.Role == store.RoleAdmin {
			admins++
		}
	}
	if len(users) != 20 || admins != 1 {
		t.Errorf("users = %d, admins = %d", len(users), admins)
	}
}

func TestLastActiveAdminIsProtected(t *testing.T) {
	db := open(t)
	admin, _ := db.CreateUser(store.User{Email: "a@x.org"})
	if _, err := db.UpdateUser(admin.ID, func(u *store.User) error { u.Status = store.StatusDisabled; return nil }); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("disable = %v", err)
	}
	if _, err := db.UpdateUser(admin.ID, func(u *store.User) error { u.Role = store.RoleUser; return nil }); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("demote = %v", err)
	}
	if err := db.DeleteUser(admin.ID); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("delete = %v", err)
	}
	if got, _ := db.User(admin.ID); got.Status != store.StatusActive || got.Role != store.RoleAdmin {
		t.Errorf("failed change was persisted: %+v", got)
	}

	other, _ := db.CreateUser(store.User{Email: "b@x.org"})
	if _, err := db.UpdateUser(other.ID, func(u *store.User) error { u.Status, u.Role = store.StatusActive, store.RoleAdmin; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteUser(admin.ID); err != nil {
		t.Errorf("delete with a second admin = %v", err)
	}
	if _, err := db.UserByEmail("a@x.org"); !errors.Is(err, store.ErrUserNotFound) {
		t.Error("email index kept the deleted user")
	}
}

func TestEmailCannotChange(t *testing.T) {
	db := open(t)
	user, _ := db.CreateUser(store.User{Email: "a@x.org"})
	updated, err := db.UpdateUser(user.ID, func(u *store.User) error { u.Email = "evil@x.org"; return nil })
	if err != nil || updated.Email != "a@x.org" {
		t.Errorf("updated = %+v, %v", updated, err)
	}
}
