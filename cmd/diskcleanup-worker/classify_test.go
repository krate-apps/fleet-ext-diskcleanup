package main

import (
	"testing"
	"time"
)

func TestClassifyTorrent_matrix(t *testing.T) {
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)
	stalledSince := now.Add(-2 * time.Hour)

	cases := []struct {
		name         string
		t            torrentSnap
		missing      bool
		stalledSince time.Time
		wantKinds    []string
	}{
		{
			name:      "error state",
			t:         torrentSnap{Hash: "A", Name: "e", State: "error", ClientID: "gw-1"},
			wantKinds: []string{kindError},
		},
		{
			name:      "missing directory",
			t:         torrentSnap{Hash: "B", Name: "m", State: "paused", Directory: "/data/gone", ClientID: "local-rtorrent"},
			missing:   true,
			wantKinds: []string{kindMissing},
		},
		{
			name:         "stalled long enough",
			t:            torrentSnap{Hash: "C", Name: "s", State: "downloading", DownRate: 0, ClientID: "local-rtorrent"},
			stalledSince: stalledSince,
			wantKinds:    []string{kindStalled},
		},
		{
			name:         "stalled too recent",
			t:            torrentSnap{Hash: "D", Name: "s2", State: "downloading", DownRate: 0},
			stalledSince: now.Add(-10 * time.Second),
			wantKinds:    nil,
		},
		{
			name:      "active download",
			t:         torrentSnap{Hash: "E", Name: "ok", State: "downloading", DownRate: 100},
			wantKinds: nil,
		},
		{
			name:      "hashing ignored for stall",
			t:         torrentSnap{Hash: "F", Name: "h", State: "hashing", DownRate: 0},
			stalledSince: stalledSince,
			wantKinds: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyTorrent(tc.t, tc.missing, tc.stalledSince, now, 1800)
			if len(got) != len(tc.wantKinds) {
				t.Fatalf("got %#v want kinds %v", got, tc.wantKinds)
			}
			for i, k := range tc.wantKinds {
				if got[i].Kind != k {
					t.Fatalf("kind[%d]=%s want %s", i, got[i].Kind, k)
				}
			}
			if len(got) > 0 && tc.t.ClientID == "gw-1" && len(got[0].Suggested) != 0 {
				t.Fatalf("gateway should have no suggested actions: %#v", got[0].Suggested)
			}
			if len(got) > 0 && isPrimaryClient(tc.t.ClientID) && len(got[0].Suggested) == 0 {
				t.Fatalf("primary should suggest actions")
			}
		})
	}
}

func TestIsOrphanPath(t *testing.T) {
	roots := []string{"/data"}
	dirs := []string{"/data/movie"}
	if !isOrphanPath("/data/loose", roots, dirs) {
		t.Fatal("expected orphan")
	}
	if isOrphanPath("/data/movie", roots, dirs) {
		t.Fatal("torrent dir not orphan")
	}
	if isOrphanPath("/data/movie/subs", roots, dirs) {
		t.Fatal("under torrent dir not orphan")
	}
	if isOrphanPath("/other/x", roots, dirs) {
		t.Fatal("outside roots not orphan")
	}
	if isOrphanPath("/data", roots, dirs) {
		t.Fatal("root itself not orphan")
	}
}

func TestLooksStalled_complete(t *testing.T) {
	if looksStalled(torrentSnap{Complete: true, DownRate: 0, State: "seeding"}, "seeding") {
		t.Fatal("complete should not stall")
	}
}
