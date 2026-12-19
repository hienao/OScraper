package service

import (
	"fmt"
	"slices"
	"strings"

	"oscraper/internal/media"
	"oscraper/internal/openlist"
)

// Only refine collisions, and only when the field actually differs in the group.
// Failed probes keep their original filename-based labels in the planner.
func probedLabels(videos []openlist.DirectoryEntry, streams map[string]*MovieStreams) map[string]string {
	if len(streams) == 0 {
		return nil
	}
	labels := map[string]string{}
	fields := map[string][5]string{}
	for _, v := range videos {
		m := streams[v.Path]
		if m == nil {
			continue
		}
		labels[v.Path] = strings.TrimSpace(media.MovieEdition(v.Name) + " " + m.resolution())
		duration := ""
		if d := m.Duration; d > 0 {
			duration = fmt.Sprintf("%dh%02dm%02ds", d/3600, d/60%60, d%60)
		}
		fields[v.Path] = [5]string{m.DynamicRange, m.VideoCodec, audioTokens(m.Audio, false), audioTokens(m.Audio, true), duration}
	}
	for i := range 5 {
		groups := map[string][]string{}
		for path, label := range labels {
			key := strings.ToLower(label)
			groups[key] = append(groups[key], path)
		}
		for _, paths := range groups {
			if len(paths) < 2 {
				continue
			}
			first := fields[paths[0]][i]
			different, complete := false, first != ""
			for _, p := range paths[1:] {
				different = different || fields[p][i] != first
				complete = complete && fields[p][i] != ""
			}
			if !different || !complete {
				continue
			}
			for _, p := range paths {
				labels[p] += " " + fields[p][i]
			}
		}
	}
	return labels
}

func audioTokens(audio []MovieAudio, language bool) string {
	var tokens []string
	for _, a := range audio {
		token := a.Codec
		if language {
			token = a.Language
		}
		if token != "" && !slices.Contains(tokens, token) {
			tokens = append(tokens, token)
		}
	}
	slices.Sort(tokens)
	label := strings.Join(tokens, "+")
	if len(label) > 48 {
		return ""
	}
	return label
}
