import { Color, Graphics, Label, Node } from 'cc';
import { arenaHeight, arenaWidth, meleeHalfAngle } from './campaign-battle';
import type { Battle, BattleEffect, FieldPickup, Point, Warning } from './campaign-battle';
import { circle, label, rect } from './camp-view';

export const fxColors = {
    rail: new Color('#D69AFF'),
    fire: new Color('#FFC05B'),
    returnBlade: new Color('#54F5D6'),
    acid: new Color('#CCF37B'),
    chain: new Color('#71BFFF'),
    frost: new Color('#ABF4FF'),
    orbit: new Color('#C3AEFF'),
    aura: new Color('#64F5CE'),
    meteor: new Color('#FFA552'),
    shield: new Color('#81D7FF'),
    slam: new Color('#FF675F'),
    neon: new Color('#F058FF'),
    violet: new Color('#996CFF'),
    gold: new Color('#FFE199'),
    white: new Color('#FFF9E2'),
};

export const tint = (c: Color, alpha: number) => new Color(c.r, c.g, c.b, Math.round(255 * Math.max(0, Math.min(1, alpha))));
const tau = 2 * Math.PI;

export function ring(g: Graphics, x: number, y: number, r: number, width: number, color: Color): void {
    g.strokeColor = color;
    g.lineWidth = width;
    g.circle(x, y, r);
    g.stroke();
}

export function line(g: Graphics, a: Point, b: Point, width: number, color: Color): void {
    g.strokeColor = color;
    g.lineWidth = width;
    g.moveTo(a.x, a.y);
    g.lineTo(b.x, b.y);
    g.stroke();
}

const polar = (p: Point, radius: number, angle: number): Point => ({
    x: p.x + Math.cos(angle) * radius, y: p.y + Math.sin(angle) * radius,
});

function path(g: Graphics, points: Point[], color: Color, width = 0, closed = false): void {
    g.moveTo(points[0].x, points[0].y);
    for (let i = 1; i < points.length; i++) g.lineTo(points[i].x, points[i].y);
    if (closed || !width) g.close();
    if (width) {
        g.strokeColor = color;
        g.lineWidth = width;
        g.stroke();
    } else {
        g.fillColor = color;
        g.fill();
    }
}

export function arc(g: Graphics, point: Point, radius: number, angle: number, sweep: number, width: number, color: Color): void {
    const steps = Math.max(4, Math.ceil(Math.abs(sweep) * 8));
    path(g, Array.from({ length: steps + 1 }, (_, i) => polar(point, radius, angle + sweep * i / steps)), color, width);
}

function shard(g: Graphics, p: Point, length: number, width: number, angle: number, color: Color): void {
    path(g, [polar(p, length, angle), polar(p, width, angle + tau / 4), polar(p, length * 0.55, angle + tau / 2),
        polar(p, width, angle - tau / 4)], color);
}

function segmented(g: Graphics, p: Point, radius: number, rotation: number, color: Color, width: number): void {
    for (let i = 0; i < 4; i++) arc(g, p, radius, rotation + tau * i / 4, 0.95, width, color);
}

function debris(g: Graphics, p: Point, age: number, count: number, reach: number, color: Color, seed: number): void {
    const fade = (1 - age) ** 0.7;
    const colorAtAge = tint(color, fade);
    for (let i = 0; i < count; i++) {
        const a = i * 2.39996 + seed;
        const d = reach * (0.23 + age * 0.94) * (0.58 + i % 5 * 0.12);
        const point = polar(p, d, a);
        point.y += Math.sin(age * Math.PI) * (8 + i % 5 * 5);
        shard(g, point, (3 + i % 4 * 1.8) * fade, (1.5 + i % 3) * fade, a + age * 4, colorAtAge);
    }
}

function rays(g: Graphics, p: Point, age: number, count: number, spread: number, color: Color, seed: number): void {
    const alpha = 1 - age;
    for (let i = 0; i < count; i++) {
        const angle = i * tau / count + seed;
        const d = (0.2 + age) * spread * (0.65 + (i % 3) * 0.18);
        const x = p.x + Math.cos(angle) * d;
        const y = p.y + Math.sin(angle) * d;
        const length = 3 + 7 * alpha;
        line(g, { x, y }, { x: x + Math.cos(angle) * length, y: y + Math.sin(angle) * length }, 1 + alpha, tint(color, alpha));
    }
}

function warning(g: Graphics, mark: Warning, now: number, hostile: boolean): void {
    const { x, y, radius } = mark;
    const p = Math.min(1, (now - mark.start) / (mark.end - mark.start));
    const color = hostile ? fxColors.slam : fxColors.meteor;
    circle(g, x, y, radius, tint(color, 0.09 + p * 0.18));
    ring(g, x, y, radius, hostile ? 2.5 : 1.5, tint(color, 0.64 + p * 0.36));
    segmented(g, mark, radius - 6, now * (hostile ? -2 : 3), tint(color, 0.62 + p * 0.38), 2.4);
    ring(g, x, y, 3 + (radius - 3) * p, 1.5, tint(color, 0.7));
    const width = 6;
    line(g, { x: x - width, y }, { x: x + width, y }, 2, color);
    line(g, { x, y: y - width }, { x, y: y + width }, 2, color);
    if (!hostile) {
        const height = (1 - p) * 105;
        const head = { x: x + height * 0.48, y: y + height };
        path(g, [{ x: head.x - 10, y: head.y + 6 }, { x: head.x + 15, y: head.y + 55 },
            { x: head.x + 42, y: head.y + 78 }, { x: head.x + 18, y: head.y + 4 }, head], tint(color, 0.45));
        line(g, { x: head.x + 22, y: head.y + 44 }, head, 5, tint(fxColors.gold, 0.81));
        shard(g, head, 10 + p * 6, 6 + p * 4, 0.92, color);
        shard(g, head, 5 + p * 5, 4, 0.92, fxColors.white);
        debris(g, { x: head.x + 10, y: head.y + 19 }, 0.3, 5, 33, color, now * 9);
    }
}

function corridorWarning(g: Graphics, mark: Warning & { origin: Point }, now: number): void {
    const progress = Math.max(0, Math.min(1, (now - mark.start) / (mark.end - mark.start)));
    const angle = Math.atan2(mark.y - mark.origin.y, mark.x - mark.origin.x);
    const ends = (point: Point, heading: number) => Array.from({ length: 9 }, (_, i) =>
        polar(point, mark.radius, heading - tau / 4 + i * Math.PI / 8));
    const outline = [...ends(mark, angle), ...ends(mark.origin, angle + Math.PI)];
    path(g, outline, tint(fxColors.slam, 0.13 + progress * 0.15));
    path(g, outline, tint(fxColors.slam, 0.78), 2, true);
    const length = Math.hypot(mark.x - mark.origin.x, mark.y - mark.origin.y);
    for (let i = 20; i < length; i += 26) {
        const tip = polar(mark.origin, i, angle);
        path(g, [polar(tip, 9, angle + 2.35), tip, polar(tip, 9, angle - 2.35)],
            tint(fxColors.slam, 0.45 + progress * 0.5), 2);
    }
}

const fieldColors = { chest: fxColors.gold, magnet: fxColors.chain, bomb: fxColors.meteor, heal: fxColors.aura };
const fieldIconBase = new Color('#101724');

function drawFieldPickup(g: Graphics, pickup: FieldPickup, now: number, ready: boolean): void {
    const { x, y, kind } = pickup;
    const color = fieldColors[kind];
    const accent = ready ? color : tint(color, 0.62);
    const pulse = 0.5 + 0.5 * Math.sin(now * 6);
    circle(g, x, y, 20, tint(color, 0.11 + 0.08 * pulse));
    circle(g, x, y, 13, fieldIconBase);
    ring(g, x, y, 13, 1.9, accent);
    if (kind === 'chest') {
        rect(g, x - 8, y - 6, 16, 11, accent, 2);
        line(g, { x: x - 8, y: y + 1 }, { x: x + 8, y: y + 1 }, 1.5, fieldIconBase);
        rect(g, x - 2, y - 1, 4, 4, fxColors.white, 1);
    } else if (kind === 'magnet') {
        arc(g, { x, y: y + 1 }, 5, Math.PI, Math.PI, 3.6, accent);
        for (const side of [-1, 1]) {
            const pole = x + side * 5;
            line(g, { x: pole, y: y + 1 }, { x: pole, y: y + 6 }, 3.6, fxColors.white);
        }
    } else if (kind === 'bomb') {
        circle(g, x - 1, y - 1, 5.2, accent);
        line(g, { x: x + 2, y: y + 2 }, { x: x + 6, y: y + 7 }, 2.2, fxColors.white);
        circle(g, x + 6, y + 7, 1.8, fxColors.white);
    } else {
        rect(g, x - 7, y - 2, 14, 4, accent, 1);
        rect(g, x - 2, y - 7, 4, 14, accent, 1);
    }
}

function bolt(g: Graphics, from: Point, to: Point, age: number, seed: number): void {
    const dx = to.x - from.x;
    const dy = to.y - from.y;
    const length = Math.hypot(dx, dy) || 1;
    const points = [from];
    for (let i = 1; i < 6; i++) {
        const wobble = Math.sin(i * 16.3 + seed + Math.floor(age * 6)) * 9;
        points.push({ x: from.x + dx * i / 6 - dy * wobble / length, y: from.y + dy * i / 6 + dx * wobble / length });
    }
    points.push(to);
    const fade = 1 - age;
    path(g, points, tint(fxColors.chain, fade * 0.18), 16);
    path(g, points, tint(fxColors.chain, fade * 0.75), 7);
    path(g, points, tint(fxColors.white, fade), 2.4);
    for (const i of [2, 4]) {
        const dir = i === 2 ? 1 : -1;
        const angle = Math.atan2(dy, dx) + dir * 0.95;
        const mid = polar(points[i], 16, angle);
        path(g, [points[i], mid, polar(mid, 12, angle + dir * 0.48)], tint(fxColors.chain, fade * 0.9), 2);
    }
    ring(g, to.x, to.y, 4 + age * 18, 2, tint(fxColors.chain, fade));
    if (age < 0.55) {
        const ion = 1 - age / 0.55;
        segmented(g, to, 9 + age * 36, seed + age * 6, tint(fxColors.white, ion), 1.7);
    }
    debris(g, to, age, 7, 32, fxColors.chain, seed);
}

function crescendo(g: Graphics, center: Point, p: number, radius: number, rotation: number, colors: Color[]): void {
    const fade = 1 - p;
    for (let band = 0; band < colors.length; band++) {
        const t = Math.max(0, (p - band * 0.055) / (1 - band * 0.055));
        if (p < band * 0.055) continue;
        const reach = radius * (0.2 + (1 - (1 - t) ** 2.65) * (1 - band * 0.12));
        const color = colors[band];
        const angle = rotation + band * 0.68 + t * (band % 2 ? -0.87 : 0.87);
        for (let i = 0; i < 3; i++) {
            const a = angle + tau * i / 3;
            arc(g, center, reach, a, 1.13, 9 * fade + 1, tint(color, 0.27 * fade));
            arc(g, center, reach, a, 1.13, 3.3 * fade + 0.9, tint(color, fade));
            const tip = polar(center, reach, a + 1.13);
            shard(g, tip, 12 * fade + 3, 4 * fade + 0.4, a + 1.13 + tau / 4, tint(fxColors.white, fade));
        }
    }
}

const damagePalette = {
    shot: fxColors.white, split: fxColors.orbit, chain: new Color('#92CCFF'),
    frost: fxColors.frost, orbit: fxColors.orbit, aura: fxColors.aura, meteor: new Color('#FFD076'),
    rail: fxColors.rail, fire: fxColors.fire, returnBlade: fxColors.returnBlade, bomb: fieldColors.bomb,
};
const damageLanes = [[0, 0], [-28, 5], [28, 5], [0, 24], [-30, 29], [30, 29],
    [-52, 14], [52, 14], [0, 47], [-53, 40], [53, 40], [0, -25]];

export class CampaignEffects {
    private readonly numbers: Label[] = [];

    constructor(private readonly parent: Node) {}

    private createNumber(): Label {
        const text = label(this.parent, '', 0, 0, 52, 24, fxColors.white, true);
        text.enableOutline = true;
        text.outlineColor = new Color('#070A17');
        text.outlineWidth = 4;
        text.enableShadow = true;
        text.shadowColor = new Color('#000000B0');
        text.shadowBlur = 2;
        return text;
    }

    private damageNumber(e: BattleEffect, age: number, index: number, occupied: Map<number, number>): void {
        if (e.amount === undefined) return;
        const rise = e.y + 20 + age * 39;
        const lanes = damageLanes.map(([x, y]) => ({
            x: Math.max(-178, Math.min(178, e.x + x * (0.86 + age * 0.42))),
            y: Math.max(-250, Math.min(252, rise + y)),
        }));
        // 按字宽和字高分格，优先使用目标周围的空位，密集怪潮下仍保留每个数字。
        const cellX = (x: number) => Math.floor((x + 192) / 27);
        const cellY = (y: number) => Math.floor((y + 270) / 21);
        const key = (x: number, y: number) => y * 32 + x;
        let pos = lanes[0];
        let best = Infinity;
        for (const lane of lanes) {
            const x = cellX(lane.x);
            const y = cellY(lane.y);
            const crowd = 8 * (occupied.get(key(x, y)) ?? 0) +
                (occupied.get(key(x - 1, y)) ?? 0) + (occupied.get(key(x + 1, y)) ?? 0) +
                (occupied.get(key(x, y - 1)) ?? 0) + (occupied.get(key(x, y + 1)) ?? 0);
            if (crowd < best) { pos = lane; best = crowd; }
            if (!crowd) break;
        }
        const cell = key(cellX(pos.x), cellY(pos.y));
        occupied.set(cell, (occupied.get(cell) ?? 0) + 1);
        const label = this.numbers[index] ?? (this.numbers[index] = this.createNumber());
        const hurt = e.kind === 'hurt';
        label.node.active = true;
        label.string = hurt ? `−${e.amount}` : String(e.amount);
        label.fontSize = hurt || e.amount >= 32 ? 24 : 21;
        const color = hurt ? fxColors.slam : damagePalette[e.source ?? 'shot'];
        label.color = tint(color, Math.min(1, (1 - age) * 3.2));
        const pop = 1 + Math.max(0, 1 - Math.abs(age - 0.11) * 6) * 0.24;
        label.node.setScale(pop, pop, 1);
        label.node.setPosition(pos.x, pos.y);
    }

    drawGround(g: Graphics, battle: Battle, now = battle.time): void {
        g.clear();
        for (const mark of battle.meteors) warning(g, mark, battle.time, false);
        for (const zone of battle.fireZones) {
            const fade = Math.max(0, Math.min(1, (zone.end - now) * 4));
            if (!fade) continue;
            const r = zone.radius;
            const color = fxColors.fire;
            circle(g, zone.x, zone.y, r, tint(color, 0.13 * fade));
            segmented(g, zone, r, now * 0.72, tint(color, 0.62 * fade), 2);
            for (let i = 0; i < 10; i++) {
                const phase = (now * (1.4 + i % 3 * 0.31) + i * 0.618) % 1;
                const foot = polar(zone, r * (0.29 + i % 4 * 0.17), i * 2.4);
                const height = (9 + r * 0.33 * phase) * fade;
                path(g, [
                    { x: foot.x - 3, y: foot.y },
                    { x: foot.x - 4, y: foot.y + height * 0.45 },
                    { x: foot.x + 5 + Math.sin(now * 9 + i) * 5, y: foot.y + height },
                    { x: foot.x + 4, y: foot.y + height * 0.25 },
                ], tint(i % 3 ? color : fxColors.white, (1 - phase) * 0.7 * fade));
            }
        }
        for (const pickup of battle.pickups) drawFieldPickup(g, pickup, now, battle.time >= (pickup.availableAt ?? 0));
        for (const mark of battle.enemyWarnings) {
            const progress = (battle.time - mark.start) / (mark.end - mark.start);
            if (mark.kind === 'charger') {
                corridorWarning(g, mark, battle.time);
            } else {
                line(g, mark.origin, mark, mark.radius * 2, tint(fxColors.slam, 0.16 + progress * 0.18));
                line(g, mark.origin, mark, 2, tint(fxColors.slam, 0.46 + progress * 0.4));
            }
        }
        const mark = battle.bossWarning;
        if (mark?.origin) corridorWarning(g, { ...mark, origin: mark.origin }, battle.time);
        else if (mark) warning(g, mark, battle.time, true);
    }

    draw(g: Graphics, battle: Battle, now = battle.time): void {
        g.clear();
        for (const blade of battle.returningBlades) {
            const direction = Math.atan2(blade.y - blade.previous.y, blade.x - blade.previous.x);
            const length = blade.radius * 2.7;
            const color = fxColors.returnBlade;
            for (let i = 1; i <= 5; i++) {
                const point = polar(blade, length * i * 0.45, direction + Math.PI);
                arc(g, point, blade.radius * (1 - i * 0.095), now * 19 - i * 0.65, 2.05,
                    5 - i * 0.64, tint(color, 0.54 - i * 0.081));
            }
            for (let i = 0; i < 3; i++) {
                const angle = now * 23 + i * tau / 3;
                arc(g, blade, blade.radius + 2, angle, 1.16, 7, tint(color, 0.72));
                arc(g, blade, blade.radius + 2, angle + 0.15, 0.97, 2.8, fxColors.white);
                shard(g, polar(blade, blade.radius + 2, angle + 1.16), 8, 3, angle + 1.8, color);
            }
            circle(g, blade.x, blade.y, 4, color);
            circle(g, blade.x, blade.y, 2.2, fxColors.white);
        }
        let smallBursts = 0;
        for (let i = battle.effects.length - 1; i >= 0; i--) {
            const e = battle.effects[i];
            const p = Math.min(1, (now - e.start) / e.duration);
            if (p >= 1) continue;
            const fade = 1 - p;
            const { x, y } = e;
            const r = e.radius ?? 28;
            switch (e.kind) {
                case 'shot':
                    if (e.end) {
                        line(g, e, e.end, 3 + 6 * fade, tint(fxColors.gold, fade * 0.5));
                        const angle = Math.atan2(e.end.y - y, e.end.x - x);
                        shard(g, e.end, 13 * fade, 3.4 * fade, angle, tint(fxColors.gold, fade));
                        rays(g, e.end, p, 4, 11, fxColors.gold, angle);
                    }
                    break;
                case 'rail': {
                    if (!e.end) break;
                    const angle = Math.atan2(e.end.y - y, e.end.x - x);
                    const width = r * (0.2 + fade * fade * 0.8);
                    line(g, e, e.end, width * 3.1, tint(fxColors.rail, fade * 0.15));
                    line(g, e, e.end, width * 2, tint(fxColors.violet, fade * 0.63));
                    line(g, e, e.end, width * 0.85, tint(fxColors.rail, fade * 0.94));
                    line(g, e, e.end, 2 + width * 0.32, tint(fxColors.white, fade));
                    for (let j = 1; j <= 5; j++) {
                        const t = j / 6;
                        const point = { x: x + (e.end.x - x) * t, y: y + (e.end.y - y) * t };
                        const side = j % 2 ? -1 : 1;
                        shard(g, polar(point, width + p * 22, angle + side * tau / 4),
                            21 * fade + 3, 3 * fade, angle, tint(fxColors.rail, fade));
                    }
                    ring(g, x, y, 6 + r * (0.4 + p * 1.25), 3 * fade + 1, tint(fxColors.rail, fade));
                    rays(g, e, p, 9, r * 1.65, fxColors.rail, angle);
                    break;
                }
                case 'fire':
                    ring(g, x, y, r * (0.56 + p * 0.55), 2 + 5 * fade, tint(fxColors.fire, fade * 0.66));
                    debris(g, e, p, 8, r, fxColors.fire, e.start);
                    break;
                case 'acid':
                    circle(g, x, y, r * (0.63 + p * 0.33), tint(fxColors.acid, fade * 0.26));
                    ring(g, x, y, r * (0.56 + p * 0.5), 3.5, tint(fxColors.slam, fade));
                    debris(g, e, p, 11, r * 1.3, fxColors.acid, e.start);
                    break;
                case 'charge': {
                    if (!e.end) break;
                    const angle = Math.atan2(e.end.y - y, e.end.x - x);
                    for (const side of [-1, 1]) {
                        const offset = angle + side * tau / 4;
                        line(g, polar(e, r * 0.63, offset), polar(e.end, r * 0.63, offset),
                            1 + 4 * fade, tint(fxColors.slam, fade * 0.72));
                    }
                    break;
                }
                case 'hatch':
                    segmented(g, e, r * (0.52 + p * 0.7), e.start + p * 2.1, tint(fxColors.acid, fade), 3);
                    debris(g, e, p, 12, r * 1.35, fxColors.acid, e.start);
                    break;
                case 'chain':
                    if (e.end) bolt(g, e, e.end, p, e.start * 19);
                    break;
                case 'hit':
                    if (p < 0.55 && smallBursts++ < 18) {
                        rays(g, e, p * 1.8, 4, 21, damagePalette[e.source ?? 'shot'], e.start);
                        shard(g, e, 12 * (1 - p * 1.8), 3, -0.6, tint(fxColors.white, fade));
                    }
                    break;
                case 'pickup':
                    if (e.end) {
                        const point = { x: x + (e.end.x - x) * p, y: y + (e.end.y - y) * p };
                        circle(g, point.x, point.y, 2 + 4 * fade, tint(fxColors.aura, fade));
                        ring(g, point.x, point.y, 5 + 11 * p, 1, tint(fxColors.aura, fade));
                    }
                    break;
                case 'chest':
                case 'heal':
                case 'magnet':
                case 'bomb': {
                    const color = fieldColors[e.kind];
                    const reach = r * (0.2 + 0.8 * (1 - fade ** 3));
                    circle(g, x, y, reach, tint(color, fade * 0.16));
                    ring(g, x, y, reach, 2 + 5 * fade, tint(color, fade));
                    if (e.kind === 'magnet') ring(g, x, y, 6 + 1.4 * r * fade, 2, tint(fxColors.white, fade));
                    else debris(g, e, p, e.kind === 'bomb' ? 19 : 8, r, color, e.start);
                    break;
                }
                case 'dust':
                    for (let j = 0; j < 3; j++) {
                        const point = polar(e, 4 + p * 12, j * tau / 3 + e.start);
                        circle(g, point.x, point.y, 2.8 + p * 3.7, tint(fxColors.gold, fade * 0.19));
                    }
                    break;
                case 'claw':
                    if (e.end && smallBursts++ < 18) {
                        const angle = Math.atan2(e.end.y - y, e.end.x - x);
                        const heavy = e.enemyKind === 'brute' || e.enemyKind === 'boss';
                        const radius = r * (1 + p * 0.1);
                        arc(g, e, radius, angle - meleeHalfAngle, meleeHalfAngle * 2, 4.5 * fade, tint(fxColors.slam, fade));
                        arc(g, e, radius, angle - meleeHalfAngle, meleeHalfAngle * 2, 1.55, tint(fxColors.white, fade * 0.9));
                        for (let j = 0; j < (heavy ? 2 : 3); j++) {
                            arc(g, e, radius - j * 4, angle - 0.83 + p * 0.28 + j * 0.17, heavy ? 1.7 : 1.16, (5 - j) * fade, tint(fxColors.slam, fade));
                            arc(g, e, radius - j * 4, angle - 0.76 + p * 0.28 + j * 0.17, heavy ? 1.5 : 0.95, 1.4, tint(fxColors.white, fade * 0.86));
                        }
                    }
                    break;
                case 'hurt': {
                    const edge = tint(fxColors.slam, 0.65 * fade);
                    rect(g, -arenaWidth / 2, -arenaHeight / 2, arenaWidth, 5, edge, 0);
                    rect(g, -arenaWidth / 2, arenaHeight / 2 - 5, arenaWidth, 5, edge, 0);
                    rect(g, -arenaWidth / 2, -arenaHeight / 2, 5, arenaHeight, edge, 0);
                    rect(g, arenaWidth / 2 - 5, -arenaHeight / 2, 5, arenaHeight, edge, 0);
                    rays(g, e, p, 6, 24, fxColors.slam, 0);
                    break;
                }
                case 'wave': {
                    const warm = (e.amount ?? 1) % 2 === 0;
                    const colors = warm ? [fxColors.neon, fxColors.violet, fxColors.gold] :
                        [fxColors.aura, fxColors.chain, fxColors.violet];
                    const cross = -310 + 620 * p;
                    for (let j = 0; j < 3; j++) {
                        const y0 = cross - 17 * j;
                        const color = colors[j];
                        const a = { x: -201, y: y0 - 85 };
                        const b = { x: 201, y: y0 + 85 };
                        line(g, a, b, 16 - j * 4, tint(color, fade * 0.19));
                        line(g, a, b, 2.2, tint(color, fade * 0.83));
                    }
                    break;
                }
                case 'combo': {
                    // 连杀使用紫、青、金三色，避免与敌方红色警戒混淆。
                    const radius = Math.min(127, 61 + (e.amount ?? 3) * 4);
                    crescendo(g, e, p, radius, e.start, [fxColors.neon, fxColors.frost, fxColors.gold]);
                    for (let j = 0; j < 8; j++) {
                        const a = e.start + j * tau / 8;
                        const d = radius * (0.26 + p * 1.05);
                        const color = j % 2 ? fxColors.neon : fxColors.aura;
                        const q = polar(e, d, a);
                        line(g, polar(e, Math.max(1, d - 27 * fade), a + 0.08), q, 2.5, tint(color, fade));
                        shard(g, q, 15 * fade, 3.5 * fade, a, tint(j % 2 ? fxColors.gold : fxColors.white, fade));
                    }
                    debris(g, e, p, 22, radius, fxColors.violet, e.start);
                    break;
                }
                case 'frost': {
                    const reach = r * (0.38 + 0.72 * Math.min(1, p * 3));
                    circle(g, x, y, reach, tint(fxColors.frost, 0.16 * fade));
                    ring(g, x, y, reach, 3 * fade + 1, tint(fxColors.frost, fade));
                    for (let j = 0; j < 8; j++) {
                        const angle = j * tau / 8 + e.start;
                        const origin = polar(e, reach * 0.54, angle);
                        shard(g, origin, reach * 0.55 * fade + 5, 6 * fade, angle + 0.13, tint(fxColors.chain, fade));
                        shard(g, origin, reach * 0.38 * fade + 4, 3 * fade, angle + 0.13, tint(fxColors.frost, fade));
                    }
                    debris(g, e, p, 11, r * 1.34, fxColors.frost, e.start);
                    break;
                }
                case 'aura': {
                    const reach = r * (0.28 + 0.82 * Math.min(1, p * 1.65));
                    circle(g, x, y, reach, tint(fxColors.aura, 0.19 * fade));
                    ring(g, x, y, reach, 11 * fade + 1, tint(fxColors.aura, fade * 0.25));
                    segmented(g, e, reach, now * 5, tint(fxColors.aura, fade), 4);
                    segmented(g, e, reach * 0.72, -now * 7, tint(fxColors.white, fade * 0.85), 2);
                    debris(g, e, p, 12, reach, fxColors.aura, e.start);
                    break;
                }
                case 'orbit':
                    if (smallBursts++ < 18) {
                        arc(g, e, r * (0.6 + p), e.start * 3, 2.4, 5 * fade, tint(fxColors.orbit, fade));
                        debris(g, e, p, 5, r, fxColors.orbit, e.start);
                    }
                    break;
                case 'shield': {
                    const reach = r * (0.58 + p * 0.55);
                    const shell = Array.from({ length: 6 }, (_, j) => polar(e, reach, j * tau / 6 + p * 0.54));
                    path(g, shell, tint(fxColors.shield, fade * 0.22));
                    path(g, shell, tint(fxColors.shield, fade), 3.4, true);
                    segmented(g, e, reach * 1.14, -now * 4, tint(fxColors.white, fade), 2.4);
                    debris(g, e, p, 14, r * 1.4, fxColors.shield, e.start);
                    break;
                }
                case 'meteor':
                case 'slam': {
                    const friendly = e.kind === 'meteor';
                    const color = fxColors[e.kind];
                    const shock = r * (0.24 + 1.14 * Math.min(1, p * 2.35));
                    circle(g, x, y, r * 0.79, tint(color, 0.15 * fade));
                    ring(g, x, y, shock, 9 * fade + 1, tint(color, fade * 0.33));
                    ring(g, x, y, shock, 2.6, tint(color, fade));
                    for (let j = 0; j < 7; j++) {
                        const a = j * tau / 7 + e.start * 1.7;
                        const b = polar(e, r * 0.33, a);
                        const c = polar(e, r * 0.56, a + (j % 2 ? 0.2 : -0.2));
                        path(g, [b, c, polar(e, r * (0.74 + j % 3 * 0.11), a)], tint(color, fade * 0.8), 2);
                    }
                    if (p < 0.44) {
                        const flash = 1 - p / 0.44;
                        const height = (friendly ? 88 : 43) * Math.sin(Math.min(1, p * 4) * Math.PI / 2) + 24;
                        path(g, [{ x: x - r * 0.32, y }, { x: x - 9, y: y + height * 0.55 },
                            { x: x + r * 0.35, y: y + height }, { x: x + 9, y: y + height * 0.22 },
                            { x: x + r * 0.37, y }], tint(color, flash * 0.74));
                        circle(g, x, y, (r * 0.32 + 4) * flash, tint(fxColors.white, flash));
                    }
                    crescendo(g, e, p, r * 1.52, e.start, friendly ?
                        [fxColors.meteor, fxColors.gold, fxColors.neon] : [fxColors.slam, fxColors.neon, fxColors.gold]);
                    debris(g, e, p, 20, r * 1.55, color, e.start);
                    rays(g, e, p, 12, r, fxColors.gold, e.start);
                    break;
                }
                case 'kill':
                case 'upgrade':
                case 'elite':
                case 'boss': {
                    const elite = e.kind === 'boss' || e.enemyKind === 'boss';
                    const goldBurst = e.kind === 'upgrade' || e.kind === 'elite';
                    if (e.kind === 'kill' && !elite && smallBursts++ >= 18) break;
                    const color = elite ? fxColors.slam : goldBurst ? fxColors.gold :
                        e.enemyKind === 'walker' ? fxColors.aura : e.enemyKind === 'brute' ? fxColors.orbit : fxColors.meteor;
                    const reach = elite ? 88 : goldBurst ? 56 : r * 2;
                    ring(g, x, y, 5 + reach * p, 2, tint(color, fade));
                    rays(g, e, p, elite ? 14 : e.kind === 'kill' ? 5 : 10, reach, color, e.start);
                    debris(g, e, p, elite ? 23 : 8, reach, color, e.start);
                    if (elite) crescendo(g, e, p, reach * 1.4, e.start, [fxColors.neon, fxColors.slam, fxColors.gold]);
                    if (elite || goldBurst) segmented(g, e, reach * (0.38 + p), now * 2, tint(color, fade), 3.2);
                    break;
                }
                case 'evolution': {
                    const color = e.evolution?.id === 'inferno' ? fxColors.fire : fxColors.chain;
                    crescendo(g, e, p, 103, e.start, [color, fxColors.gold, fxColors.white]);
                    rays(g, e, p, 12, 91, fxColors.gold, e.start);
                    break;
                }
            }
        }
        const occupied = new Map<number, number>();
        let visible = 0;
        for (let i = battle.damageEvents.length - 1; i >= 0; i--) {
            const event = battle.damageEvents[i];
            const p = (now - event.start) / event.duration;
            if (p < 1) this.damageNumber(event, p, visible++, occupied);
        }
        for (let i = visible; i < this.numbers.length; i++) this.numbers[i].node.active = false;
    }
}
