package handler

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gin-gonic/gin"
	"oscraper/internal/model"
	"oscraper/internal/music"
	"oscraper/pkg/response"
)

const sourcesKey = "music.providers.v1"

type sourceChoice struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}
type sourceStatus struct {
	sourceChoice
	Configured bool `json:"configured"`
	Builtin    bool `json:"builtin"`
	music.Health
}

// Only the ordered names and switches are stored. Endpoints and credentials
// come exclusively from the server's startup configuration.
func (h *MusicHandler) sources() ([]sourceStatus, []music.Provider, error) {
	var row model.SystemSetting
	if err := h.db.Where("key = ?", sourcesKey).Limit(1).Find(&row).Error; err != nil {
		return nil, nil, err
	}
	var choices []sourceChoice
	if row.Key != "" {
		if err := json.Unmarshal([]byte(row.Value), &choices); err != nil {
			return nil, nil, err
		}
	}
	available := map[string]music.Provider{}
	for _, p := range h.providers {
		available[p.Name()] = p
		hp, ok := p.(music.HTTPProvider)
		choices = append(choices, sourceChoice{p.Name(), row.Key == "" && (!ok || hp.Enabled)})
	}
	var status []sourceStatus
	var enabled []music.Provider
	for _, c := range choices {
		p := available[c.Name]
		if p == nil {
			continue
		}
		delete(available, c.Name)
		s := sourceStatus{sourceChoice: c, Configured: true}
		if hp, ok := p.(music.HTTPProvider); ok {
			s.Configured = hp.Endpoint != ""
			s.Enabled = c.Enabled && s.Configured
			s.Builtin = hp.Builtin()
			s.Health = hp.Health()
			hp.Enabled = s.Enabled
			p = hp
		}
		status = append(status, s)
		if s.Enabled {
			enabled = append(enabled, p)
		}
	}
	return status, enabled, nil
}
func (h *MusicHandler) Providers(c *gin.Context) {
	status, _, err := h.sources()
	if err != nil {
		response.Internal(c, "music.settings", "Cannot load music settings")
		return
	}
	response.Success(c, gin.H{"providers": status})
}
func (h *MusicHandler) SaveProviders(c *gin.Context) {
	var r struct {
		Providers []sourceChoice `json:"providers"`
	}
	if !bindJSON(c, &r) {
		return
	}
	status, _, err := h.sources()
	if err != nil {
		response.Internal(c, "music.settings", "Cannot load music settings")
		return
	}
	known := map[string]bool{}
	for _, s := range status {
		known[s.Name] = s.Configured
	}
	for _, s := range r.Providers {
		if configured, ok := known[s.Name]; !ok || (s.Enabled && !configured) {
			response.BadRequest(c, "music.provider", "Unknown or unconfigured source")
			return
		}
		delete(known, s.Name)
	}
	if len(known) != 0 {
		response.BadRequest(c, "music.provider", "Incomplete order")
		return
	}
	b, _ := json.Marshal(r.Providers)
	if h.db.Save(&model.SystemSetting{Key: sourcesKey, Value: string(b)}).Error != nil {
		response.Internal(c, "music.settings", "Cannot save music settings")
		return
	}
	h.Providers(c)
}
func (h *MusicHandler) TestProvider(c *gin.Context) {
	for _, source := range h.providers {
		p, ok := source.(music.HTTPProvider)
		if !ok || p.Name() != c.Param("name") || p.Endpoint == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		err := p.Probe(ctx)
		message := ""
		if err != nil {
			message = err.Error()
			if errors.Is(err, context.DeadlineExceeded) {
				message = "timeout"
			}
		}
		response.Success(c, gin.H{"ok": err == nil, "reason": message, "resume_at": p.Health().Resume})
		return
	}
	response.BadRequest(c, "music.provider", "Unknown or unconfigured source")
}
