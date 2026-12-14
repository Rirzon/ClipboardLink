package main

const trayWidth = 230
const trayHeight = 126
const trayRowHeight = 32

var trayRows = [...]int{7, 41, 87}

func trayHit(x, y int) int {
	if x < 6 || x >= trayWidth-6 {
		return -1
	}
	for i, top := range trayRows {
		if y >= top && y < top+trayRowHeight {
			return i
		}
	}
	return -1
}

func trayPosition(px, py, left, top, right, bottom int32) (int32, int32) {
	x, y := px-12, py-trayHeight-8
	if y < top+4 {
		y = py + 8
	}
	if x > right-trayWidth-4 {
		x = right - trayWidth - 4
	}
	if x < left+4 {
		x = left + 4
	}
	if y > bottom-trayHeight-4 {
		y = bottom - trayHeight - 4
	}
	if y < top+4 {
		y = top + 4
	}
	return x, y
}
