package main

import "testing"

func TestTrayHit(t *testing.T) {
	for _, v := range []struct{ x, y, want int }{{12, 7, 0}, {12, 38, 0}, {12, 39, -1}, {12, 41, 1}, {12, 72, 1}, {12, 80, -1}, {12, 87, 2}, {12, 118, 2}, {12, 119, -1}, {0, 20, -1}, {229, 20, -1}, {12, -2, -1}} {
		if got := trayHit(v.x, v.y); got != v.want {
			t.Fatalf("hit %d,%d = %d, want %d", v.x, v.y, got, v.want)
		}
	}
}
func TestTrayPosition(t *testing.T) {
	for _, v := range []struct{ x, y, l, t, r, b int32 }{{1919, 1079, 0, 0, 1920, 1040}, {1, 0, 0, 0, 1920, 1040}, {-10, 100, -1920, 0, 0, 1080}, {-1900, 5, -1920, 0, 0, 1080}} {
		x, y := trayPosition(v.x, v.y, v.l, v.t, v.r, v.b)
		if x < v.l || y < v.t || x+trayWidth > v.r || y+trayHeight > v.b {
			t.Fatalf("outside work area: %d,%d", x, y)
		}
	}
}
