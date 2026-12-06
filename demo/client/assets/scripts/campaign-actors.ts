import { Color, Graphics } from 'cc';
import { meleeHalfAngle, meleeReach } from './campaign-battle';
import type { Battle, Enemy, EnemyKind, Point } from './campaign-battle';
import { circle } from './camp-view';
import { arc, fxColors, line, ring, tint } from './campaign-effects';

const outline = new Color('#0A1421');
const shadow = new Color('#070D1755');
const contact = new Color('#070D1788');
const white = new Color('#FFF4DA');
const boots = new Color('#26384A');
const navy = new Color('#365977');
const armor = new Color('#73ADC4');
const steel = new Color('#C4E4E8');
const visor = new Color('#386D85');
const gold = new Color('#FFBA53');
const rust = new Color('#AE423C');
const scarf = new Color('#FF7654');
const clothLight = new Color('#FFA579');
const bone = new Color('#C2A48F');

export const monsterPalettes = {
    walker: [new Color('#436754'), new Color('#95C36B'), new Color('#D6FF88'), new Color('#B5D392')],
    runner: [new Color('#8A4535'), new Color('#F38752'), new Color('#FFE17C'), new Color('#FFAE73')],
    spitter: [new Color('#45502A'), new Color('#9EAD4D'), new Color('#E8FC87'), new Color('#C4D86C')],
    charger: [new Color('#69313A'), new Color('#CA6153'), new Color('#FFE1A0'), new Color('#EB9174')],
    splitter: [new Color('#493050'), new Color('#9F6196'), new Color('#EEAFF0'), new Color('#C992C6')],
    brute: [new Color('#514169'), new Color('#A08BAE'), new Color('#FF92D6'), new Color('#C4B1CB')],
    boss: [new Color('#663253'), new Color('#D25575'), new Color('#FFBC85'), new Color('#EA8B91')],
} satisfies Record<EnemyKind, Color[]>;

type MonsterLook = 'fins' | 'plates' | 'spores' | 'ice' | 'vents' | 'coils' | 'crown';
const monsterLooks: readonly { ids: readonly number[]; style: MonsterLook; palette: Color[] }[] = [
    { ids: [11, 12, 24], style: 'fins', palette: ['#225E65', '#55A8A2', '#7CFFE2', '#B5D9B5'].map(hex => new Color(hex)) },
    { ids: [13, 14, 25], style: 'plates', palette: ['#763E39', '#BC6D54', '#FFD584', '#E1AC83'].map(hex => new Color(hex)) },
    { ids: [15, 16, 26], style: 'spores', palette: ['#632A67', '#AF68AE', '#E8FF87', '#DEA0DF'].map(hex => new Color(hex)) },
    { ids: [17, 18, 27], style: 'ice', palette: ['#2D5483', '#6E9CCD', '#9EFFEF', '#D0EFFF'].map(hex => new Color(hex)) },
    { ids: [19, 20, 28], style: 'vents', palette: ['#6B3436', '#A4584E', '#FFD97C', '#EC9971'].map(hex => new Color(hex)) },
    { ids: [21, 22, 29], style: 'coils', palette: ['#42366B', '#816DC0', '#75EEFF', '#CBB3F4'].map(hex => new Color(hex)) },
    { ids: [23, 30], style: 'crown', palette: ['#593554', '#985D92', '#FF8ACA', '#DE9BB9'].map(hex => new Color(hex)) },
];
const monsterLookById = new Map(monsterLooks.flatMap(look => look.ids.map(id => [id, look] as const)));

function drawMonsterGear(a: Actor, style: MonsterLook, boss: boolean, base: Color, glow: Color): void {
    const height = boss ? 3 : 0;
    switch (style) {
        case 'fins':
            a.shape(outline, [-13, 5], [-19, 15 + height], [-7, 12 + height], [-4, 5]);
            a.shape(glow, [-12, 7], [-16, 13 + height], [-8, 10 + height], [-6, 6]);
            break;
        case 'plates':
            for (const x of [-10, 9]) {
                a.shape(outline, [x - 5, 5], [x - 6, 12 + height], [x + 2, 15 + height], [x + 5, 8]);
                a.shape(base, [x - 4, 7], [x - 4, 11 + height], [x + 1, 13 + height], [x + 3, 8]);
                a.disk(x - 1, 10 + height, 1, glow);
            }
            break;
        case 'spores':
            for (let i = 0; i < 3; i++) {
                const x = -14 + i * 6, y = 9 + i * 3 + height;
                a.disk(x, y, 3.8, outline);
                a.disk(x, y, 2.9, base);
                a.disk(x - 0.8, y + 0.8, 1.3, glow);
            }
            break;
        case 'ice':
            for (let i = 0; i < 3; i++) {
                const x = -14 + i * 5, y = 6 + height;
                a.shape(outline, [x - 3, y], [x - 4, y + 7 + i * 2], [x + 4, y + 4], [x + 3, y - 2]);
                a.shape(glow, [x - 1, y], [x - 3, y + 5 + i * 2], [x + 2, y + 3]);
            }
            break;
        case 'vents':
            for (const x of [-11, 10]) {
                a.shape(outline, [x - 4, 6], [x - 4, 17 + height], [x + 2, 18 + height], [x + 4, 7]);
                a.shape(base, [x - 2, 8], [x - 2, 15 + height], [x + 1, 16 + height], [x + 2, 8]);
                a.seam(glow, 1.3, [x - 2, 12 + height], [x + 2, 13 + height]);
            }
            break;
        case 'coils':
            for (const x of [-11, 9]) {
                a.limb([x, 7], [x - 2, 17 + height], 4, base);
                for (let i = 0; i < 3; i++) a.seam(glow, 1.2, [x - 4, 11 + i * 2 + height], [x + 1, 10 + i * 2 + height]);
            }
            break;
        case 'crown':
            a.shape(outline, [-11, 8], [-15, 17 + height], [-9, 15 + height], [-7, 23 + height],
                [-3, 17 + height], [4, 17 + height], [11, 24 + height], [11, 14 + height], [14, 16 + height], [11, 7]);
            a.shape(base, [-10, 9], [-12, 15 + height], [-8, 13 + height], [-7, 20 + height],
                [-4, 15 + height], [5, 15 + height], [9, 20 + height], [9, 13 + height], [11, 14 + height], [10, 9]);
            break;
    }
}

const ease = (t: number) => Math.max(0, Math.min(1, t));
type Vertex = [number, number];

class Actor {
    private readonly cos: number;
    private readonly sin: number;

    constructor(private g: Graphics, private x: number, private y: number, private scale: number, private face: number, tilt = 0) {
        this.cos = Math.cos(tilt);
        this.sin = Math.sin(tilt);
    }

    point(x: number, y: number): Point {
        return { x: this.x + (x * this.cos - y * this.sin) * this.scale * this.face,
            y: this.y + (x * this.sin + y * this.cos) * this.scale };
    }

    shape(color: Color, ...vertices: Vertex[]): void {
        const g = this.g;
        const [first, ...rest] = vertices;
        const start = this.point(...first);
        g.moveTo(start.x, start.y);
        for (const vertex of rest) {
            const p = this.point(...vertex);
            g.lineTo(p.x, p.y);
        }
        g.close();
        g.fillColor = color;
        g.fill();
    }

    disk(x: number, y: number, radius: number, color: Color): void {
        const p = this.point(x, y);
        circle(this.g, p.x, p.y, radius * this.scale, color);
    }

    seam(color: Color, width: number, from: Vertex, to: Vertex): void {
        line(this.g, this.point(...from), this.point(...to), width * this.scale, color);
    }

    limb(a: Vertex, b: Vertex, width: number, color: Color): void {
        const from = this.point(...a);
        const to = this.point(...b);
        line(this.g, from, to, (width + 2.4) * this.scale, outline);
        line(this.g, from, to, width * this.scale, color);
        circle(this.g, to.x, to.y, width * 0.49 * this.scale, color);
    }
}

function contactShadow(g: Graphics, p: Point, radius: number): void {
    g.fillColor = shadow;
    g.ellipse(p.x, p.y - radius * 0.48, radius, radius * 0.43);
    g.fill();
    g.fillColor = contact;
    g.ellipse(p.x, p.y - radius * 0.62, radius * 0.72, radius * 0.23);
    g.fill();
}

export function drawRanger(g: Graphics, battle: Battle, now = battle.time): void {
    const p = battle.player;
    const running = Math.hypot(p.moveX, p.moveY) > 0.01;
    const step = running ? Math.sin(p.walk * 0.23) : 0;
    const bob = running ? Math.abs(step) * 2.6 : Math.sin(now * 4) * 0.65;
    const kick = (1 - ease((now - p.shotAt) / 0.19)) ** 2;
    const hurt = 1 - ease((now - p.hitAt) / 0.2);
    const face = p.facing;
    const aim = Math.atan2(p.aimY, p.aimX * face);
    const x = p.x + p.impactX * hurt * 6;
    const y = p.y + p.impactY * hurt * 5 + bob - hurt * 2;
    const fallen = p.hp <= 0 ? ease((now - p.hitAt) / 0.31) : 0;
    const a = new Actor(g, x, y - fallen * 6, 1.13, face, fallen * 1.27 + hurt * 0.12);
    const plate = hurt > 0.66 ? white : armor;
    const flutter = Math.sin(now * 14) * (running ? 3.5 : 1.7);
    contactShadow(g, p, 14);
    if (battle.shieldReady) {
        ring(g, p.x, p.y + 2, 22, 1.8, tint(fxColors.shield, 0.57));
        ring(g, p.x, p.y + 2, 25, 1, tint(fxColors.shield, 0.18));
    }

    // 围巾的折边随步伐起伏，护胫与靴子跟随各自的脚落地。
    a.shape(outline, [-6, 9], [-15, 7], [-24, 8 + flutter], [-28, 5 + flutter],
        [-23, 1 + flutter], [-27, -2 + flutter], [-18, -2], [-10, 2], [-5, 3]);
    a.shape(rust, [-7, 7], [-15, 5], [-24, 6 + flutter], [-25, 5 + flutter],
        [-21, 1 + flutter], [-24, flutter], [-18, 0], [-10, 3], [-6, 4]);
    a.shape(scarf, [-7, 8], [-15, 6], [-24, 7 + flutter], [-26, 5 + flutter],
        [-21, 3 + flutter], [-15, 3], [-7, 5]);
    a.seam(clothLight, 0.9, [-23, 5.6 + flutter], [-17, 5]);
    const rear: Vertex = [-6 - step * 5, -13 + Math.max(0, step * 3) - bob];
    const front: Vertex = [4 + step * 5, -14 + Math.max(0, -step * 3) - bob];
    a.limb([-4, -4], rear, 4, boots);
    a.limb(rear, [rear[0] + 3.3, rear[1]], 3.6, boots);
    a.limb([3, -5], front, 5.3, navy);
    a.seam(plate, 2, [front[0] - 0.5, front[1] + 4.3], [front[0] + 0.2, front[1] + 1.8]);
    a.limb(front, [front[0] + 4, front[1]], 3.8, boots);
    a.seam(armor, 0.9, [front[0] + 1, front[1] + 0.8], [front[0] + 4, front[1] + 0.8]);
    a.shape(outline, [-10, 4], [-7, 9], [5, 10], [10, 3], [7, -8], [-7, -8]);
    a.shape(navy, [-8, 3], [-6, 7], [5, 8], [8, 2], [5, -6], [-6, -6]);
    a.shape(plate, [-6, 5], [-1, 7], [5, 6], [6, 2], [1, -1], [-5, 1]);
    a.shape(steel, [-5, 4.8], [-1, 6.2], [4, 5.5], [0, 4], [-4, 2.6]);
    a.shape(visor, [-4, 1], [1, -1], [6, 2], [4, -2.3], [1, -3.2]);
    a.shape(boots, [-7, -3.7], [6, -3.7], [5, -6.8], [-6, -6.8]);
    a.shape(gold, [-0.5, -4], [3, -4], [2.6, -6.3], [-0.5, -6.3]);
    a.shape(scarf, [-8, 8], [-3, 9], [6, 8], [4, 5], [-2, 5.8], [-6, 5.3]);
    a.shape(outline, [-10, 14], [-8, 18.7], [-4, 21], [2.5, 20.2],
        [7, 16.8], [8, 11], [4, 6.8], [-3, 7], [-8, 9.7]);
    a.shape(navy, [-8.3, 14], [-6.7, 17.7], [-3.5, 19.5], [2, 19],
        [5.8, 16], [6.5, 11.3], [3.3, 8.1], [-3, 8.5], [-6.8, 10.5]);
    a.shape(plate, [-8.2, 14.4], [-6.6, 17.9], [-3.5, 19.6], [2.3, 18.9],
        [5.6, 16.5], [-1.2, 16], [-4.6, 13]);
    a.shape(steel, [-6.5, 16.5], [-3.5, 19.1], [1.9, 18.5], [3.5, 17.7], [-3.4, 17.5]);
    a.shape(outline, [-4, 14.5], [6.3, 15.6], [7, 13.2], [4.8, 10], [-3.2, 10.7]);
    a.shape(visor, [-2.8, 13.7], [6.1, 14.7], [5.6, 12.2], [3.4, 11.3], [-2.5, 11.7]);
    a.seam(fxColors.aura, 1.1, [-2.2, 13], [5.4, 14]);
    a.disk(-6, 12, 1.15, gold);
    const gun = (u: number, v = 0): Vertex => [
        (u - kick * 4) * Math.cos(aim) - v * Math.sin(aim),
        3 + (u - kick * 4) * Math.sin(aim) + v * Math.cos(aim),
    ];
    a.limb([4, 3], gun(8, -2.8), 5.1, navy);
    a.shape(outline, gun(3.7, 1.8), gun(7, 4), gun(16, 4), gun(17.6, 2.6),
        gun(20, 2.6), gun(20, -2.6), gun(13.4, -2.6), gun(10, -4), gun(6, -3.1));
    a.shape(navy, gun(5.1, 1.6), gun(7.3, 2.8), gun(16, 2.8),
        gun(16.5, 0), gun(12.3, -2.2), gun(6.8, -2.2));
    a.shape(plate, gun(6.6, 2.3), gun(8, 2.8), gun(15.5, 2.8),
        gun(16.2, 1.3), gun(12.5, 0.7), gun(7, 0.9));
    a.seam(fxColors.aura, 1, gun(10, 0), gun(14.5, 0));
    a.shape(steel, gun(17.3, 1.7), gun(19.1, 1.7), gun(19.1, -1.6), gun(17.3, -1.6));
    a.shape(plate, [1.1, 5.1], [4.8, 6.6], [7.3, 4.6], [6.1, 1.7], [3.3, 1.4]);
    a.seam(steel, 1, [2.5, 4.9], [4.9, 5.6]);
    if (kick > 0.25) {
        a.shape(gold, gun(20, -1.5), gun(23, -5.3), gun(22, -1.7),
            gun(31 + kick * 5), gun(22, 1.7), gun(23, 5.3));
        a.shape(white, gun(20, -1.2), gun(26 + kick * 3), gun(20, 1.2));
    }
}

export function drawMonster(g: Graphics, e: Enemy, battle: Battle, now = battle.time): void {
    const look = monsterLookById.get(e.monsterId);
    const [dark, base, glow, edge] = look?.palette ?? monsterPalettes[e.kind];
    const moving = e.moving ?? false;
    const stride = moving ? Math.sin((e.walk ?? 0) * (e.kind === 'runner' ? 0.42 : 0.31)) : 0;
    const bossCharge = e.kind === 'boss' ? battle.bossWarning : undefined;
    const wind = bossCharge ? ease((now - bossCharge.start) / (bossCharge.end - bossCharge.start)) :
        e.strikeAt !== undefined && e.windupAt !== undefined ? ease((now - e.windupAt) / (e.strikeAt - e.windupAt)) : 0;
    const swing = 1 - ease((now - (e.swipeAt ?? -Infinity)) / 0.25);
    const hurt = 1 - ease((now - (e.hitAt ?? -Infinity)) / 0.16);
    const face = e.facing ?? (battle.player.x < e.x ? -1 : 1);
    const frozen = now < (e.frozenUntil ?? 0);
    const flash = hurt > 0.65 ? white : frozen ? fxColors.frost : base;
    const highlight = hurt > 0.65 || frozen ? white : edge;
    const appear = 0.78 + ease((now - (e.born ?? -Infinity)) / 0.24) * 0.22;
    const scale = (e.kind === 'runner' ? 1.04 : Math.max(1.08, e.radius / 12)) * appear;
    const bounce = moving ? Math.abs(stride) * 2.2 : Math.sin(now * 4 + e.x) * 0.55;
    const x = e.x + (e.impactX ?? 0) * hurt * 7 - face * wind * 3 + face * swing * 4;
    const y = e.y + (e.impactY ?? 0) * hurt * 6 + bounce - wind * 3;
    const a = new Actor(g, x, y, scale, face);
    contactShadow(g, e, e.radius + 1);
    if (look) drawMonsterGear(a, look.style, e.kind === 'boss', flash, glow);

    if (e.kind === 'spitter') {
        // 蓄力时毒囊膨胀，喙尖的毒液随之变亮。
        a.limb([-6, -1], [-11 - stride * 4, -10], 3.6, dark);
        a.limb([5, -2], [8 + stride * 4, -10], 4, flash);
        a.shape(outline, [-16, 2], [-14, 10], [-8, 15], [-1, 13], [5, 8], [8, 0], [3, -6], [-9, -6]);
        a.shape(dark, [-14, 2], [-12, 9], [-7, 13], [-1, 11], [5, 5], [6, 0], [2, -4], [-8, -4]);
        const sac = 5.3 + wind * 2.4;
        a.disk(-6, 7, sac + 1.3, outline);
        a.disk(-6, 7, sac, wind > 0.6 ? glow : flash);
        a.shape(highlight, [-10, 8], [-8, 11 + wind * 2], [-4, 11 + wind * 2], [-7, 9]);
        a.seam(dark, 1.1, [-10, 5], [-7, 3 - wind * 2]);
        a.seam(dark, 1.1, [-7, 3 - wind * 2], [-2, 5]);
        a.shape(flash, [-13, 1], [-9, 1], [-6, -2], [-10, -3]);
        a.shape(outline, [0, 4], [6, 10], [12, 9], [19, 3], [14, -3], [6, -2], [1, -4]);
        a.shape(flash, [2, 3], [7, 8.4], [11, 7.6], [17, 3], [13, -1], [6, 0]);
        a.shape(highlight, [5, 5], [7.8, 7.7], [11, 6.8], [8.7, 5.9]);
        a.seam(dark, 1.2, [10, 1.7], [16, 2.3]);
        a.disk(8, 4.1, 1.15, outline);
        a.disk(8.5, 4.4, 0.8, glow);
        a.disk(15 + wind * 3, 2, 1 + wind * 2.1, glow);
    } else if (e.kind === 'charger') {
        const rush = e.chargeHits ? 1 : 0;
        a.limb([-8, -3], [-12 + stride * 5, -11], 4.8, dark);
        a.limb([8, -4], [9 - stride * 5, -11], 5, flash);
        a.shape(outline, [-18, 2], [-12, 9], [-5, 11], [4, 10], [12, 7], [18, 2], [11, -7], [-11, -6]);
        a.shape(dark, [-16, 2], [-11, 7], [-5, 9], [4, 8], [11, 5], [15, 1], [10, -5], [-10, -4]);
        a.shape(flash, [-15, 2], [-11, 7], [-7, 8], [-5, 4], [-8, -2], [-12, -2]);
        a.shape(flash, [-7, 5], [-4, 9], [1, 8], [3, 4], [-1, -2], [-6, 0]);
        a.shape(highlight, [-11, 6], [-8, 7.7], [-8, 5], [-12, 3.5]);
        a.shape(highlight, [-5, 6.2], [-3, 8.2], [0.7, 7.3], [-1, 5.3]);
        a.shape(flash, [2, 7], [7, 7.8], [13, 4], [10, -3], [4, -2]);
        a.shape(highlight, [3.5, 6.4], [7.2, 6.9], [11.5, 4.4], [7.7, 4.5]);
        a.shape(outline, [6, 3], [13, 4], [10, 0], [6, 0.4]);
        a.shape(glow, [7, 2.5], [11.4, 3.1], [9.6, 1.1]);
        const horn: Vertex = [23 + rush * 5, 6 - wind * 5];
        a.shape(outline, [10, 0], [16, 4], horn, [20, -4], [11, -6]);
        a.shape(bone, [12, -1], [17, 2], horn, [19, -3], [12, -4]);
        a.shape(glow, [13, -0.8], [17, 2], horn, [18, 0]);
    } else if (e.kind === 'splitter') {
        a.limb([-6, -3], [-9 - stride * 5, -12], 4.5, dark);
        a.limb([6, -3], [9 + stride * 5, -12], 4.5, flash);
        a.shape(outline, [-15, -4], [-16, 6], [-9, 14], [0, 12], [8, 15], [15, 7], [16, -4], [7, -10], [-8, -9]);
        a.shape(dark, [-13, -3], [-14, 5], [-9, 12], [-2, 10], [0, 5], [4, 12],
            [8, 13], [14, 6], [14, -3], [7, -8], [-8, -7]);
        a.shape(flash, [-13, 6], [-9, 12], [-3, 10], [-1, 6], [-4, 0], [-10, 0]);
        a.shape(flash, [2, 7], [7, 13], [11, 11], [14, 6], [11, 1], [5, 2]);
        a.shape(highlight, [-12, 6.5], [-9, 11.4], [-4, 10], [-8, 9]);
        a.shape(highlight, [4, 9.1], [7, 12.4], [10.5, 10.8], [7, 10.5]);
        a.shape(outline, [-11, 6.4], [-5, 7.8], [-5, 4], [-9, 3.7]);
        a.shape(outline, [6, 8], [12, 8], [11, 4.7], [7, 4.5]);
        a.seam(glow, 1.4, [-9.9, 5.6], [-6.2, 6.6]);
        a.seam(glow, 1.4, [7.4, 6.7], [10.7, 6.7]);
        a.shape(glow, [1, 10], [-2.6, 4], [0.8, 2], [-2, -7], [4.3, 1.5], [1.3, 5.2]);
        a.limb([9, 0], [14 + swing * 7, -4 + wind * 9], 3.8, flash);
    } else if (e.kind === 'runner') {
        // 四足追猎兽：弓背、尖耳和两组交错步态。
        a.limb([-7, -3], [-10 + stride * 6, -11], 3.3, dark);
        a.limb([7, -3], [7 - stride * 6 + swing * 6, -11], 3.1, dark);
        a.shape(outline, [-21, 5], [-15, 4], [-11, 2], [-10, 6], [-5, 10], [4, 7],
            [8, 12], [10, 9], [13, 12], [13, 7], [18, 3], [14, -2], [9, -4], [-8, -6], [-14, -1]);
        a.shape(flash, [-18, 4], [-13, 2.5], [-10, 1], [-8.8, 5], [-5, 8], [5, 5],
            [8.2, 9.7], [9.8, 7.3], [12, 9.6], [11.8, 6.1], [16, 3], [13, -1], [9, -2], [-7, -4], [-13, 0]);
        a.shape(dark, [-9, -1], [-6, 4], [5, 4], [7, 0], [2, -3], [-6, -4]);
        a.shape(highlight, [-10, 3], [-5, 7.6], [4, 5.4], [-3, 4.6], [-6, 2]);
        a.shape(flash, [-5, 3], [-1, 3.7], [-3.2, -1], [-5.5, -2]);
        a.shape(highlight, [7, 4.3], [10, 8.3], [10.7, 4.3], [14.2, 2.1], [9.2, 2.5]);
        a.shape(outline, [9, 0.4], [15, 1.3], [12, -2.3], [8, -2.4]);
        a.shape(bone, [11.1, 0.6], [13.6, 0.8], [12.2, -0.9]);
        a.limb([-6, -2], [-9 - stride * 6, -11], 3, flash);
        a.limb([6, -2], [9 + stride * 6 + swing * 8, -10 + wind * 5], 3.2, flash);
        a.shape(outline, [8, 4.6], [13.4, 4.6], [12.2, 2.1], [9.2, 1.8]);
        a.shape(glow, [8.8, 3.9], [12.5, 3.9], [10.8, 2.7]);
    } else if (e.kind === 'walker') {
        // 感染者：破防护服、不对称骨爪和半张呼吸面罩。
        a.limb([-4, -4], [-5 - stride * 4, -12], 4.2, dark);
        a.limb([4, -5], [5 + stride * 4, -13], 4, flash);
        a.limb([-6, 3], [-11 - stride * 2, -4], 3.7, dark);
        a.shape(outline, [-10, 5], [-5, 9], [4, 6], [9, 1], [5, -8], [-6, -7]);
        a.shape(dark, [-8, 4], [-4, 7], [5, 4], [7, 0], [4, -6], [-5, -5]);
        a.shape(flash, [-7, 4.6], [-4, 6], [3, 4], [0, 1], [-1, -4], [-4, -1], [-6, -2]);
        a.shape(highlight, [-6, 4.5], [-4, 5.4], [0, 4.3], [-2.7, 3.5], [-5.3, 1.6]);
        a.shape(outline, [-4, 10], [-2, 14.4], [3, 16], [8, 13.6], [10, 9], [7, 4], [0, 4]);
        a.shape(flash, [-2.4, 10.5], [-1, 13.5], [3, 14.5], [7, 12.7], [8.3, 9], [6, 5.4], [0, 5.6]);
        a.shape(highlight, [-1, 12.8], [3, 14], [6.2, 12.6], [1.3, 12], [-0.3, 10.9]);
        a.shape(outline, [3, 10], [8.3, 9.5], [8.3, 6.1], [5.4, 4.8], [2, 6.1]);
        a.seam(bone, 1, [4.7, 7.3], [7.1, 7.3]);
        a.seam(glow, 1.3, [4.4, 11.4], [7, 11.1]);
        const claw: Vertex = [12 + stride * 3 + swing * 11 - wind * 7, 1 + wind * 10];
        a.limb([4, 3], claw, 4, flash);
        a.shape(outline, [claw[0] - 1.5, claw[1] + 2.4], [claw[0] + 4.5, claw[1] + 2],
            [claw[0] + 4.4, claw[1] - 2.7], [claw[0] - 1, claw[1] - 2.6]);
        a.seam(bone, 1.1, [claw[0], claw[1] + 1], [claw[0] + 3.8, claw[1] + 1.5]);
        a.seam(bone, 1.1, [claw[0], claw[1] - 1], [claw[0] + 3.8, claw[1] - 1.5]);
    } else {
        // 卫士是宽肩方盔；首领有冠角、骨刃和胸口裂隙。
        const boss = e.kind === 'boss';
        a.limb([-5, -4], [-7 - stride * 4, -12], 5, dark);
        a.limb([5, -4], [7 + stride * 4, -12], 5, flash);
        a.shape(outline, [-14, 8], [-10, 12], [-4, 8], [5, 8], [10, 12], [15, 6], [10, -2], [6, -8], [-6, -8], [-11, -2]);
        a.shape(dark, [-12, 6], [-9, 10], [-3, 7], [5, 7], [10, 9], [12, 5], [8, -2], [5, -6], [-5, -6]);
        a.shape(flash, [-12, 7], [-8, 10], [-4, 5], [-8, 1], [-12, 3]);
        a.shape(highlight, [-12, 7], [-8, 10], [-5.3, 6.8], [-8, 7.6], [-11.1, 5.1]);
        a.shape(flash, [6, 5], [10, 10], [14, 6], [11, 1], [8, 0]);
        a.shape(highlight, [7.4, 6], [10, 9.4], [13, 6.4], [10.2, 7.2]);
        a.shape(flash, [-6, 5], [6, 5], [7, 2], [3, -3], [-4, -3], [-7, 1]);
        a.shape(dark, [-5, 1], [0, 0], [6, 2], [3.7, -1.6], [-4, -2.3]);
        a.seam(highlight, 1, [-5, -4.6], [3.4, -4.6]);
        if (boss) {
            a.shape(outline, [-5, 11], [-10, 17], [-10, 24], [-3, 17], [-1, 14]);
            a.shape(bone, [-4.8, 14.2], [-8.5, 18], [-9, 22.5], [-4, 17]);
            a.shape(outline, [4, 16], [12, 24], [12, 17], [7, 11]);
            a.shape(bone, [6, 15.8], [11, 22], [10.7, 17.6], [7.3, 13.8]);
        }
        a.shape(outline, [-5, 13], [-3, 17], [6, 17], [9, 13], [7, 7], [-4, 7]);
        a.shape(flash, [-3, 13], [-2, 16], [5, 16], [7, 13], [5, 9], [-3, 9]);
        a.shape(highlight, [-3, 13.5], [-2, 16], [5, 16], [6.3, 14.4], [1.5, 14.6]);
        a.shape(outline, [-2, 12], [7, 12], [5, 9.5], [-2, 9.5]);
        a.shape(glow, [-1, 11.5], [6, 11.5], [4.5, 10.4], [-1, 10.4]);
        if (boss) {
            a.shape(outline, [-4.6, 3.9], [-0.7, 5.7], [5.3, 3.3], [2.6, -1.4], [0.1, -5]);
            a.shape(glow, [-3.3, 3.5], [-0.3, 4.8], [4, 3.2], [1.4, -0.3], [0.3, -3.8]);
            a.shape(wind > 0.15 ? white : bone, [-1.5, 3.3], [0.2, 4.1], [2.8, 3], [0.5, 0.3]);
        } else {
            a.seam(dark, 1.1, [-4.5, 3.6], [-0.4, 2.2]);
            a.seam(dark, 1.1, [1, 2.2], [5.2, 3.8]);
        }
        const hand: Vertex = [12 - wind * 6 + swing * 9, -4 + wind * 17 + swing * 4];
        a.limb([9, 4], hand, boss ? 6 : 6.8, flash);
        if (boss) {
            a.shape(outline, [hand[0] - 2, hand[1] + 1.8], [hand[0] + 9, hand[1] + 5],
                [hand[0] + 6, hand[1] - 1.4], [hand[0] + 2, hand[1] - 4.8]);
            a.shape(bone, [hand[0] - 0.5, hand[1] + 0.9], [hand[0] + 8, hand[1] + 4.2],
                [hand[0] + 5, hand[1] - 1.5], [hand[0] + 2.4, hand[1] - 3]);
            a.seam(glow, 0.9, [hand[0] + 1, hand[1] + 0.9], [hand[0] + 7.5, hand[1] + 3.8]);
        } else {
            a.seam(highlight, 1.25, [hand[0] - 1.4, hand[1] + 1.5], [hand[0] + 1.7, hand[1] + 0.8]);
        }
    }

    if (e.strikeAt !== undefined && e.aim && !bossCharge && !e.attackTarget) {
        const direction = Math.atan2(e.aim.y, e.aim.x);
        arc(g, e, meleeReach(e.radius), direction - meleeHalfAngle, meleeHalfAngle * 2, 1.8, tint(fxColors.slam, 0.55 + wind * 0.45));
    }
    if (frozen) {
        for (const side of [-1, 1]) {
            const px = e.x + side * (e.radius + 4);
            const py = e.y - 3 + Math.sin(now * 8 + side) * 5;
            line(g, { x: px - 2, y: py - 3 }, { x: px + 2, y: py + 4 }, 2.2, fxColors.frost);
        }
    }
}
