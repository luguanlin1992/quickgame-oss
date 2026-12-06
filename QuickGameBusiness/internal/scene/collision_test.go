package scene

import (
	"testing"
	"time"
)

func TestMapCollisionBlocksWallsAndSlidesOnFreeAxis(t *testing.T) {
	tiles := []Tile{
		0, 1, 0,
		0, 0, 0,
		0, 0, 0,
	}
	if !collidesCircle(tiles, 3, 3, 64+32, 32, 12) {
		t.Fatal("circle intersecting a wall tile must collide")
	}
	if collidesCircle(tiles, 3, 3, 32, 32, 12) {
		t.Fatal("circle fully inside an open tile must pass")
	}
	m := &member{x: 52, y: 32, dx: 1, dy: 1, lastInputAt: time.Unix(1, 0), lastIntegrated: time.Unix(1, 0)}
	if !integrateMember(m, tiles, 3, 3, time.Unix(1, 0).Add(100*time.Millisecond)) {
		t.Fatal("free Y axis should move while wall blocks X")
	}
	if m.x != 52 || m.y <= 32 {
		t.Fatalf("sliding position=(%v,%v), want x=52 and y>32", m.x, m.y)
	}
}

func TestMapCollisionKeepsRadiusInsideBoundsAndStopsAtObstacle(t *testing.T) {
	tiles := make([]Tile, 4*2)
	tiles[1] = Tile(1)
	m := &member{x: 32, y: 32, dx: 1, lastInputAt: time.Unix(1, 0), lastIntegrated: time.Unix(1, 0)}
	for i := 1; i <= 20; i++ {
		integrateMember(m, tiles, 4, 2, time.Unix(1, 0).Add(time.Duration(i)*100*time.Millisecond))
	}
	if m.x > 52 || m.x < 12 || m.y < 12 || m.y > 116 {
		t.Fatalf("player escaped wall or radius-aware bounds: (%v,%v)", m.x, m.y)
	}
	if collidesCircle(tiles, 4, 2, m.x, m.y, 12) {
		t.Fatalf("player ended inside obstacle: (%v,%v)", m.x, m.y)
	}
}
