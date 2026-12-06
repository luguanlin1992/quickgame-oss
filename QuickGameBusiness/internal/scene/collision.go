package scene

import "math"

const playerRadius = 12.0

// collidesCircle 判断玩家圆形是否越界或与任一种障碍相交；切片尺寸必须与地图尺寸一致。
func collidesCircle(tiles []Tile, width, height int, x, y, radius float64) bool {
	mapW, mapH := float64(width*mapTileSize), float64(height*mapTileSize)
	if width <= 0 || height <= 0 || len(tiles) != width*height || x-radius < 0 || y-radius < 0 || x+radius > mapW || y+radius > mapH {
		return true
	}
	minX := int(math.Floor((x - radius) / mapW * float64(width)))
	maxX := int(math.Floor((x + radius) / mapW * float64(width)))
	minY := int(math.Floor((y - radius) / mapH * float64(height)))
	maxY := int(math.Floor((y + radius) / mapH * float64(height)))
	if maxX >= width {
		maxX = width - 1
	}
	if maxY >= height {
		maxY = height - 1
	}
	for ty := minY; ty <= maxY; ty++ {
		for tx := minX; tx <= maxX; tx++ {
			if tiles[ty*width+tx] == 0 {
				continue
			}
			left, top := float64(tx*mapTileSize), float64(ty*mapTileSize)
			right, bottom := left+mapTileSize, top+mapTileSize
			closestX := math.Max(left, math.Min(x, right))
			closestY := math.Max(top, math.Min(y, bottom))
			dx, dy := x-closestX, y-closestY
			if dx*dx+dy*dy < radius*radius {
				return true
			}
		}
	}
	return false
}

// openSpawns 按文件格子顺序返回所有空地格中心，调用方保证参与人数不超过空地格数。
func openSpawns(tiles []Tile, width, height int) [][2]float64 {
	out := make([][2]float64, 0)
	for i, tile := range tiles {
		if tile == 0 {
			x, y := i%width, i/width
			out = append(out, [2]float64{float64(x*mapTileSize) + mapTileSize/2, float64(y*mapTileSize) + mapTileSize/2})
		}
	}
	return out
}

func firstOpenSpawn(tiles []Tile, width, height int) (float64, float64) {
	spawns := openSpawns(tiles, width, height)
	return spawns[0][0], spawns[0][1]
}
