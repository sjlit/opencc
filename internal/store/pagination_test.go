package store

import "testing"

func TestNormalizePage(t *testing.T) {
	cases := []struct {
		limit, offset         int
		wantLimit, wantOffset int
	}{
		{0, 0, DefaultPageLimit, 0},
		{50, 10, 50, 10},
		{MaxPageLimit + 1, -5, MaxPageLimit, 0},
	}
	for _, tc := range cases {
		limit, offset := NormalizePage(tc.limit, tc.offset)
		if limit != tc.wantLimit || offset != tc.wantOffset {
			t.Fatalf("NormalizePage(%d,%d) = %d,%d; want %d,%d",
				tc.limit, tc.offset, limit, offset, tc.wantLimit, tc.wantOffset)
		}
	}
}

func TestLikePatternEscapesWildcards(t *testing.T) {
	if got := LikePattern(`50%_!`); got != `%50!%!_!!%` {
		t.Fatalf("LikePattern = %q", got)
	}
}
