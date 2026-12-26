package model

import "time"

// MusicTrack stores a read-only scan snapshot and the eventual selected match.
type MusicTrack struct {
	ID                            uint          `gorm:"primaryKey" json:"id"`
	TargetID                      *uint         `gorm:"index" json:"target_id"`
	Target                        *ScrapeTarget `gorm:"foreignKey:TargetID;constraint:OnDelete:CASCADE" json:"-"`
	Path                          string        `gorm:"size:2000;not null" json:"path"`
	Artist                        string        `gorm:"size:500" json:"artist,omitempty"`
	AlbumArtist                   string        `gorm:"size:500" json:"album_artist,omitempty"`
	Album                         string        `gorm:"size:500" json:"album,omitempty"`
	Title                         string        `gorm:"size:500" json:"title,omitempty"`
	Genre                         string        `gorm:"size:500" json:"genre,omitempty"`
	Codec                         string        `gorm:"size:500" json:"codec,omitempty"`
	TrackNumber, DiscNumber, Year int
	Duration                      float64
	Bitrate, SampleRate, Channels int
	EmbeddedArtwork, Cue          bool
	Source                        string `gorm:"size:20;default:local"`
	Provider                      string `gorm:"size:200" json:"provider,omitempty"`
	ExternalID                    string `gorm:"size:200" json:"external_id,omitempty"`
	Confidence                    float64
	Explanation                   string `gorm:"size:1000"`
	CreatedAt, UpdatedAt          time.Time
}

func (MusicTrack) TableName() string { return "music_tracks" }
