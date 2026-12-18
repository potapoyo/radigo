package radigo

import (
	"context"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCollectTimeshiftRepairsGapAndKeepsTemporalOrder(t *testing.T) {
	start := time.Date(2026, 9, 8, 1, 0, 0, 0, location)
	n := 0
	got, err := collectTimeshiftSegments(context.Background(), start, start.Add(20*time.Second), func(cursor time.Time) ([]timedSegment, error) {
		n++
		if n == 1 {
			return []timedSegment{{"z", start, 5 * time.Second}, {"later", start.Add(15 * time.Second), 5 * time.Second}}, nil
		}
		if n == 2 {
			return []timedSegment{{"stale", start, 5 * time.Second}}, nil
		}
		if !cursor.Equal(start.Add(5 * time.Second)) {
			t.Fatalf("skipped gap: %s", cursor)
		}
		return []timedSegment{{"a", start.Add(15 * time.Second), 5 * time.Second}, {"same", start.Add(5 * time.Second), 5 * time.Second}, {"same", start.Add(10 * time.Second), 5 * time.Second}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"z", "same", "same", "a"}) {
		t.Fatalf("got=%v", got)
	}
}

func TestCollectTimeshiftFailsOnPersistentGap(t *testing.T) {
	start := time.Now()
	n := 0
	_, err := collectTimeshiftSegments(context.Background(), start, start.Add(time.Minute), func(time.Time) ([]timedSegment, error) { n++; return nil, nil })
	if err == nil || n != 8 || !strings.Contains(err.Error(), "playlist_segments=0") {
		t.Fatalf("err=%v calls=%d", err, n)
	}
}

func TestDescribeTimeshiftGap(t *testing.T) {
	cursor := time.Date(2026, 12, 17, 3, 52, 59, 0, location)
	segments := []timedSegment{
		{"before", cursor.Add(-10 * time.Second), 5 * time.Second},
		{"covering", cursor.Add(-2 * time.Second), 5 * time.Second},
		{"after", cursor.Add(20 * time.Millisecond), 5 * time.Second},
	}
	got := describeTimeshiftGap(cursor, segments)
	for _, want := range []string{
		"playlist_segments=3",
		"before_end=2026-12-17T03:52:54+09:00",
		"after_start=2026-12-17T03:52:59.02+09:00",
		"covering_start=2026-12-17T03:52:57+09:00",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("diagnostics %q do not contain %q", got, want)
		}
	}
}

func TestCollectTimeshiftCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := collectTimeshiftSegments(ctx, time.Now(), time.Now().Add(time.Hour), func(time.Time) ([]timedSegment, error) { t.Fatal("fetch called"); return nil, nil })
	if err != context.Canceled {
		t.Fatal(err)
	}
}

func TestParseTimedPlaylist(t *testing.T) {
	base, _ := url.Parse("https://audio.invalid/dir/list")
	input := "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-PROGRAM-DATE-TIME:2026-09-08T01:00:00.005+09:00\n#EXTINF:5.035,\nz.aac\n#EXTINF:5.035,\n../a.aac\n#EXT-X-ENDLIST\n"
	got, err := parseTimedPlaylist(strings.NewReader(input), base)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].URI != "https://audio.invalid/a.aac" || got[1].Start.Sub(got[0].Start) != 5035*time.Millisecond {
		t.Fatalf("got=%+v", got)
	}
	for _, bad := range []string{"#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-ENDLIST\n", strings.ReplaceAll(input, "#EXT-X-PROGRAM-DATE-TIME:2026-09-08T01:00:00.005+09:00\n", ""), strings.Replace(input, "#EXTINF:5.035,", "#EXT-X-KEY:METHOD=AES-128,URI=\"key\"\n#EXTINF:5.035,", 1)} {
		if _, err := parseTimedPlaylist(strings.NewReader(bad), base); err == nil {
			t.Fatal(fmt.Sprintf("accepted %q", bad))
		}
	}
}

func TestCollectTimeshiftProgramBoundary(t *testing.T) {
	start := time.Date(2026, 9, 9, 1, 0, 0, 0, location)
	for _, offset := range []time.Duration{26 * time.Millisecond, -26 * time.Millisecond, programStartTolerance} {
		t.Run(offset.String(), func(t *testing.T) {
			first := start.Add(offset)
			calls := 0
			got, err := collectTimeshiftSegments(context.Background(), start, start.Add(10*time.Second), func(cursor time.Time) ([]timedSegment, error) {
				calls++
				if calls == 1 {
					return []timedSegment{{"old", first.Add(-10 * time.Second), 5 * time.Second}, {"first", first, 5035 * time.Millisecond}}, nil
				}
				if !cursor.Equal(first.Add(5035 * time.Millisecond)) {
					t.Fatalf("cursor=%s", cursor)
				}
				return []timedSegment{{"first", first, 5035 * time.Millisecond}, {"second", first.Add(5035 * time.Millisecond), 5035 * time.Millisecond}}, nil
			})
			if err != nil || !reflect.DeepEqual(got, []string{"first", "second"}) || calls != 2 {
				t.Fatalf("got=%v err=%v calls=%d", got, err, calls)
			}
		})
	}
}

func TestCollectTimeshiftRejectsRealGaps(t *testing.T) {
	start := time.Date(2026, 9, 9, 1, 0, 0, 0, location)
	for _, initial := range []bool{true, false} {
		t.Run(fmt.Sprintf("initial=%v", initial), func(t *testing.T) {
			calls := 0
			_, err := collectTimeshiftSegments(context.Background(), start, start.Add(20*time.Second), func(cursor time.Time) ([]timedSegment, error) {
				calls++
				if !initial && calls == 1 {
					return []timedSegment{{"first", start, 5 * time.Second}}, nil
				}
				offset := 26 * time.Millisecond
				if initial {
					offset = programStartTolerance + time.Millisecond
				}
				return []timedSegment{{"after-gap", cursor.Add(offset), 5 * time.Second}}, nil
			})
			want := 8
			if !initial {
				want = 9
			}
			if err == nil || !strings.Contains(err.Error(), "missing audio") || calls != want {
				t.Fatalf("err=%v calls=%d", err, calls)
			}
		})
	}
}
