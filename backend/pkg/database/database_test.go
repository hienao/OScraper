package database

import (
	"path/filepath"
	"testing"
	"time"

	"oscraper/config"
	"oscraper/internal/model"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type legacyScrapeTarget struct {
	ID            uint `gorm:"primaryKey"`
	ConnectionID  uint `gorm:"index;not null"`
	Name          string
	RootPath      string
	LibraryType   string
	RenameEnabled bool
	Enabled       bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (legacyScrapeTarget) TableName() string { return "scrape_targets" }

type legacyScrapeJob struct {
	ID           uint `gorm:"primaryKey"`
	TargetID     uint
	ConnectionID uint `gorm:"not null"`
}

func (legacyScrapeJob) TableName() string { return "scrape_jobs" }

func TestOpenAppliesInitialMigrationIdempotently(t *testing.T) {
	cfg := &config.Config{SQLitePath: filepath.Join(t.TempDir(), "app.db")}
	for attempt := 0; attempt < 2; attempt++ {
		db, err := Open(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !db.Migrator().HasTable(&model.ScrapeJob{}) || !db.Migrator().HasTable(&model.ScrapeJobOperation{}) {
			t.Fatal("scrape job tables were not created")
		}
		var migrations int64
		if err := db.Model(&model.SchemaMigration{}).Count(&migrations).Error; err != nil {
			t.Fatal(err)
		}
		if migrations != 6 {
			t.Fatalf("expected six applied migrations, got %d", migrations)
		}
		sqlDB, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		if err := sqlDB.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLocalSourceMigrationUpgradesExistingOpenListTargets(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "legacy.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.SchemaMigration{}, &legacyScrapeTarget{}, &legacyScrapeJob{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.SchemaMigration{Version: 1, Name: "initial_public_schema"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&legacyScrapeTarget{ConnectionID: 7, Name: "Movies", RootPath: "/movies", LibraryType: "movie", Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := applyMigrations(db); err != nil {
		t.Fatal(err)
	}
	var target model.ScrapeTarget
	if err := db.First(&target).Error; err != nil {
		t.Fatal(err)
	}
	if target.SourceType != "openlist" || target.ConnectionID == nil || *target.ConnectionID != 7 {
		t.Fatalf("legacy target was not upgraded safely: %#v", target)
	}
	var migrations int64
	if err := db.Model(&model.SchemaMigration{}).Count(&migrations).Error; err != nil {
		t.Fatal(err)
	}
	if migrations != 6 {
		t.Fatalf("expected all migrations after upgrade, got %d", migrations)
	}
}

func TestMusicMigrationRetainsLegacyTracks(t *testing.T) {
	db, err := Open(&config.Config{SQLitePath: filepath.Join(t.TempDir(), "upgrade.db")})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	for _, statement := range []string{"DELETE FROM schema_migrations WHERE version=6", "DROP TABLE music_tracks", "CREATE TABLE music_tracks (id integer PRIMARY KEY,target_id integer NOT NULL,path text NOT NULL)", "INSERT INTO music_tracks VALUES (1,0,'old.mp3')"} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := applyMigrations(db); err != nil {
		t.Fatal(err)
	}
	var track model.MusicTrack
	if err := db.First(&track).Error; err != nil || track.TargetID != nil || track.Path != "old.mp3" {
		t.Fatal(track, err)
	}
	if !db.Migrator().HasIndex(&track, "TargetID") || !db.Migrator().HasConstraint(&track, "Target") {
		t.Fatal("missing target index or foreign key")
	}
}
