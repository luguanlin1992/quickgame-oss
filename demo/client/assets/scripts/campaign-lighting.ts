import { Color, Node, Sprite, UITransform } from 'cc';
import type { Battle, BattleEffect, Point } from './campaign-battle';
import { campaignTerrain } from './campaign-terrain';
import { fxColors } from './campaign-effects';
import { node } from './camp-view';
import { glowResources } from './ui-glow';

const cyan = new Color('#33DEFF');
const violet = new Color('#A45EFF');
const pink = new Color('#FF46A2');
const amber = new Color('#FF9B30');
const red = new Color('#FF334E');
const mint = new Color('#37FFB2');
const blue = new Color('#426CFF');
const stageLights = [[mint, blue], [cyan, violet], [pink, blue]];
const priority: Partial<Record<BattleEffect['kind'], number>> = {
    rail: 6, fire: 4, acid: 4, charge: 3, meteor: 5, slam: 5, boss: 5, combo: 4, wave: 3, frost: 3, chain: 3,
    shield: 3, aura: 3, orbit: 2, kill: 2, shot: 1, pickup: 1,
};
const glowPoolSize = 44;

type GlowSlot = { sprite: Sprite; size: UITransform; color: Color };

/** 共享软光贴图、材质和固定大小的节点池。游戏暂停时光效和模拟用同一时钟。 */
export class CampaignLighting {
    private readonly slots: GlowSlot[];
    private cursor = 0;
    private stage?: Battle['chapter'];
    private palette: readonly [Color, Color] = [mint, blue];

    constructor(parent: Node) {
        const { frame, material } = glowResources();
        this.slots = Array.from({ length: glowPoolSize }, () => {
            const light = node(parent, '柔光', 0, 0, 1, 1);
            light.active = false;
            const sprite = light.addComponent(Sprite);
            sprite.customMaterial = material;
            sprite.sizeMode = Sprite.SizeMode.CUSTOM;
            sprite.spriteFrame = frame;
            return { sprite, size: light.getComponent(UITransform)!, color: new Color() };
        });
    }

    private light(x: number, y: number, width: number, height: number, color: Color, opacity: number, angle = 0): void {
        if (this.cursor >= this.slots.length || opacity < 0.015) return;
        const slot = this.slots[this.cursor++];
        slot.size.setContentSize(width, height);
        slot.sprite.node.setPosition(x, y);
        slot.sprite.node.angle = angle;
        slot.color.set(color.r, color.g, color.b, Math.round(255 * Math.min(1, opacity)));
        slot.sprite.color = slot.color;
        slot.sprite.node.active = true;
    }

    private beam(a: Point, b: Point, color: Color, opacity: number, width: number): void {
        const dx = b.x - a.x;
        const dy = b.y - a.y;
        this.light((a.x + b.x) / 2, (a.y + b.y) / 2, Math.hypot(dx, dy) * 1.8 + 18,
            width, color, opacity, Math.atan2(dy, dx) * 180 / Math.PI);
    }

    draw(battle: Battle, now: number): void {
        this.cursor = 0;
        const chapter = battle.chapter;
        if (this.stage !== chapter) {
            this.stage = chapter;
            const terrain = chapter.mapType === 'solo' ? campaignTerrain(chapter.id) : undefined;
            this.palette = terrain ? [new Color(terrain.lights[0]), new Color(terrain.lights[1])] :
                [stageLights[chapter.id - 1]?.[0] ?? mint, stageLights[chapter.id - 1]?.[1] ?? blue];
        }
        const [a, b] = this.palette;
        this.light(-177, 110 + Math.sin(now * 0.7) * 81, 330, 465, a, 0.24, -24);
        this.light(186, -107 + Math.sin(now * 0.56) * 79, 380, 510, b, 0.3, 23);
        this.light(battle.player.x, battle.player.y, 95, 78, cyan, 0.18);
        const warning = battle.bossWarning;
        if (warning) this.light(warning.x, warning.y, warning.radius * 2.5, warning.radius * 2.5, red, 0.19);
        for (const mark of battle.meteors) {
            const p = Math.max(0, Math.min(1, (now - mark.start) / (mark.end - mark.start)));
            this.beam(mark, { x: mark.x + (1 - p) * 82, y: mark.y + (1 - p) * 158 }, amber, 0.52, 43);
        }

        for (const blade of battle.returningBlades) {
            this.light(blade.x, blade.y, 61, 61, fxColors.returnBlade, 0.62);
        }
        const events = battle.effects.filter(e => priority[e.kind] && now < e.start + e.duration)
            .sort((x, y) => (priority[y.kind] ?? 0) - (priority[x.kind] ?? 0) || y.start - x.start);
        for (const e of events) {
            if (this.cursor >= this.slots.length - 6) break;
            const p = Math.max(0, (now - e.start) / e.duration);
            const fade = (1 - p) ** 1.5;
            const size = (e.radius ?? 26) * (2.35 + p * 1.2);
            const { x, y } = e;
            switch (e.kind) {
                case 'meteor':
                case 'slam': {
                    const hostile = e.kind === 'slam';
                    this.light(x, y, size * 1.46, size * 1.46, hostile ? pink : amber, fade * 0.83);
                    this.light(x, y + 34, size * 0.57, size * 1.84, hostile ? red : fxColors.gold, fade * 0.91, -23);
                    this.light(x, y, size * 0.43, size * 0.37, fxColors.white, fade * fade);
                    break;
                }
                case 'rail':
                    if (e.end) {
                        this.beam(e, e.end, fxColors.rail, fade * 0.93, 65 + (e.radius ?? 15));
                        this.light(x, y, 104, 104, fxColors.white, fade * 0.87);
                    }
                    break;
                case 'fire':
                    this.light(x, y, size * 1.12, size, amber, fade * 0.56);
                    break;
                case 'acid':
                    this.light(x, y, size, size, fxColors.acid, fade * 0.47);
                    break;
                case 'charge':
                    if (e.end) this.beam(e, e.end, red, fade * 0.46, 38);
                    break;
                case 'chain':
                    if (e.end) {
                        this.beam(e, e.end, violet, fade * 0.82, 41);
                        this.light(e.end.x, e.end.y, 67, 67, cyan, fade * 0.92);
                    }
                    break;
                case 'combo':
                    this.light(x, y, 235, 195, violet, fade * 0.65);
                    this.light(x, y + 13, 155, 77, pink, fade * 0.71, -29);
                    this.light(x, y, 65, 62, cyan, fade * 0.8);
                    break;
                case 'boss':
                    this.light(x, y + 30, 210, 280, pink, fade * 0.9);
                    this.light(x, y, 125, 105, red, fade);
                    break;
                case 'wave':
                    this.light(-163, 70, 210, 450, a, fade * 0.52, -24);
                    this.light(173, -50, 210, 450, b, fade * 0.52, -24);
                    break;
                case 'frost':
                    this.light(x, y, size, size, blue, fade * 0.87);
                    this.light(x, y, size * 0.62, size * 0.62, cyan, fade * 0.84);
                    break;
                case 'aura': this.light(x, y, size, size, mint, fade * 0.67); break;
                case 'shield': this.light(x, y, size, size, cyan, fade * 0.82); break;
                case 'orbit': this.light(x, y, size, size * 0.64, violet, fade * 0.74); break;
                case 'kill': this.light(x, y, size * 1.36, size * 1.28, e.enemyKind === 'boss' ? pink : amber, fade * 0.67); break;
                case 'shot': if (e.end) this.beam(e, e.end, amber, fade * 0.68, 36); break;
                case 'pickup': this.light(x, y, 38, 38, mint, fade * 0.64); break;
            }
        }
        // 为持续移动的弹道和旋刃预留少量光斑。
        for (const blade of battle.blades) this.light(blade.x, blade.y, 53, 53, violet, 0.36);
        for (const bullet of battle.bullets.slice(-8)) {
            this.beam({ x: bullet.x - bullet.dx * 0.047, y: bullet.y - bullet.dy * 0.047 },
                bullet, bullet.side ? violet : amber, 0.39, 25);
        }
        for (let i = this.cursor; i < this.slots.length; i++) this.slots[i].sprite.node.active = false;
    }
}
