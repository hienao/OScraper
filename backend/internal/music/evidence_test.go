package music

import "testing"

func TestRecommendation(t *testing.T) {
	local := Tags{Artist: "  Band   Name ", Title: "曲目", Duration: 180, Reliable: true}
	match := Candidate{ID: "id", Artist: "band name", Title: local.Title, Duration: 181.8}
	check := func(want, file string, tags Tags, done bool, cs ...Candidate) {
		t.Helper()
		if got := Recommendation(tags, file, cs, done); got != want {
			t.Fatalf("%s: got %q want %q", file, got, want)
		}
	}
	check("eligible", "1.flac", local, true, match)
	check("ambiguous", "1.flac", local, true, match, match)
	check("ambiguous", "1.flac", local, false, match)
	for _, file := range []string{"01 (Live).mp3", "曲目翻唱.flac", "曲目（现场版）.m4a", "Cover.mp3", "Acoustic Remix.flac"} {
		check("version", file, local, true, match)
	}
	other := match
	other.Version = "Bonus"
	check("version", "1.flac", local, true, other)
	for _, duration := range []float64{178.1, 182, 205, 180000} {
		other = match
		other.Duration = duration
		want := "distance"
		if duration > 1800 {
			want = "duration"
		}
		check(want, "1.flac", local, true, other)
	}
	other = match
	other.Artist = "different"
	check("metadata", "1.flac", local, true, other)
	other = match
	other.Title = "different"
	check("metadata", "1.flac", local, true, other)
	other = match
	other.ID = ""
	check("metadata", "1.flac", local, true, other)
	other = match
	other.Duration = 0
	check("duration", "1.flac", local, true, other)
	local.Reliable = false
	check("duration", "1.flac", local, true, match)
	local.Reliable = true
	local.Artist = ""
	match.Artist = ""
	check("metadata", "1.flac", local, true, match)
}
