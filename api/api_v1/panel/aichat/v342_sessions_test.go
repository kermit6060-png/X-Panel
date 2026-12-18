package aichat

import (
	"fmt"
	"path/filepath"
	"testing"

	"sun-panel/models"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func v342DB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "v342.db")), &gorm.Config{NamingStrategy: schema.NamingStrategy{SingularTable: true}})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.AiSession{}, &models.AiMessage{}, &models.AiProposal{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func v342Seed(t *testing.T, db *gorm.DB, id string, uid int, actor string, updated int64, msgs []string) {
	t.Helper()
	if err := db.Create(&models.AiSession{ID: id, UserId: uint(uid), Actor: actor, CreatedAt: updated, UpdatedAt: updated}).Error; err != nil {
		t.Fatal(err)
	}
	for i, m := range msgs {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		db.Create(&models.AiMessage{SessionId: id, Role: role, Content: m, CreatedAt: updated + int64(i)})
	}
}

func TestV342ListSessionsBatched(t *testing.T) {
	db := v342DB(t)
	now := nowMs()
	day := int64(86400_000)
	v342Seed(t, db, "s_new", 1, "u:1", now-day, []string{"  最新   的问题 ", "答", "第二问", "答2"})
	v342Seed(t, db, "s_mid", 1, "u:1", now-10*day, []string{"十天前", "答"})
	v342Seed(t, db, "s_old", 1, "u:1", now-31*day, []string{"过期的", "答"})
	v342Seed(t, db, "s_empty", 1, "u:1", now, nil)
	v342Seed(t, db, "s_other", 2, "u:2", now, []string{"别人的", "答"})
	v342Seed(t, db, "s_noUser", 1, "u:1", now-2*day, []string{"x"})
	db.Model(&models.AiMessage{}).Where("session_id = ?", "s_noUser").Update("role", "assistant")

	got := ListSessions(db, 1, "u:1", 30)
	if len(got) != 2 {
		t.Fatalf("want 2 sessions, got %+v", got)
	}
	if got[0].ID != "s_new" || got[0].Title != "最新 的问题" || got[0].Count != 4 {
		t.Errorf("first row wrong: %+v", got[0])
	}
	if got[1].ID != "s_mid" || got[1].Count != 2 {
		t.Errorf("second row wrong: %+v", got[1])
	}
	if one := ListSessions(db, 1, "u:1", 1); len(one) != 1 || one[0].ID != "s_new" {
		t.Errorf("limit not applied: %+v", one)
	}
}

func TestV342PurgeSessions(t *testing.T) {
	db := v342DB(t)
	now := nowMs()
	day := int64(86400_000)
	for i := 0; i < 450; i++ {
		v342Seed(t, db, fmt.Sprintf("s_old%03d", i), 1, "u:1", now-40*day, []string{"旧", "答"})
	}
	v342Seed(t, db, "s_keep", 1, "u:1", now-29*day, []string{"留着", "答"})
	db.Create(&models.AiProposal{ID: "p_old", SessionId: "s_old000", UserId: 1, Summary: "x", Changes: "[]", Status: "done"})

	if n := PurgeSessions(db); n != 450 {
		t.Fatalf("purged %d, want 450", n)
	}
	var ns, nm, np int64
	db.Model(&models.AiSession{}).Count(&ns)
	db.Model(&models.AiMessage{}).Count(&nm)
	db.Model(&models.AiProposal{}).Count(&np)
	if ns != 1 || nm != 2 || np != 1 {
		t.Errorf("after purge sessions=%d messages=%d proposals=%d, want 1/2/1", ns, nm, np)
	}
	if n := PurgeSessions(db); n != 0 {
		t.Errorf("second purge removed %d", n)
	}
}
