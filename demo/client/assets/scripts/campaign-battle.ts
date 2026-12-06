import type { BattleMonsterDefinition, BattleSkillDefinition, CampaignBattleSetup, CampaignStageDefinition } from './generated/campaign_pb';

export type MapType = 'solo' | 'coop';

export type Chapter = {
    mapType: MapType;
    id: number;
    name: string;
    challenge?: boolean;
    repeatRewards?: readonly { name: string; quantity: number }[];
    duration: number;
    waves: readonly Wave[];
    bossMonsterId: number;
    bossFirstWarning: number;
    bossWarning: number;
    bossRecovery: number;
    encounter?: SoloEncounter;
};

type Wave = { at: number; interval: number; amount: number; monsterId: number };
type SoloEncounter = {
    bossMonsterId: number;
    bossPattern: 'slam' | 'line' | 'alternate';
    eliteMonsterId: number;
    eliteAt: number;
    waveCompanions: Readonly<Partial<Record<number, number>>>;
};

// 现有单人关的额外机制，以战斗进度安排精英和补给。
const soloEncounters: Readonly<Partial<Record<number, SoloEncounter>>> = {
    1: { bossMonsterId: 4, bossPattern: 'slam', eliteMonsterId: 3, eliteAt: 0.66, waveCompanions: { 8: 1, 2: 8 } },
    2: { bossMonsterId: 5, bossPattern: 'line', eliteMonsterId: 9, eliteAt: 0.62, waveCompanions: { 2: 1, 9: 2, 3: 9 } },
    3: { bossMonsterId: 6, bossPattern: 'alternate', eliteMonsterId: 10, eliteAt: 0.64, waveCompanions: { 10: 2, 8: 2, 9: 10 } },
    4: { bossMonsterId: 24, bossPattern: 'slam', eliteMonsterId: 11, eliteAt: 0.60, waveCompanions: { 11: 12, 13: 11 } },
    5: { bossMonsterId: 25, bossPattern: 'line', eliteMonsterId: 14, eliteAt: 0.63, waveCompanions: { 13: 12, 14: 13 } },
    6: { bossMonsterId: 26, bossPattern: 'alternate', eliteMonsterId: 15, eliteAt: 0.60, waveCompanions: { 15: 16, 16: 12 } },
    7: { bossMonsterId: 27, bossPattern: 'line', eliteMonsterId: 18, eliteAt: 0.61, waveCompanions: { 18: 17, 21: 18 } },
    8: { bossMonsterId: 28, bossPattern: 'slam', eliteMonsterId: 19, eliteAt: 0.63, waveCompanions: { 19: 13, 20: 19 } },
    9: { bossMonsterId: 29, bossPattern: 'line', eliteMonsterId: 22, eliteAt: 0.62, waveCompanions: { 21: 22, 22: 17 } },
    10: { bossMonsterId: 30, bossPattern: 'alternate', eliteMonsterId: 23, eliteAt: 0.62, waveCompanions: { 20: 23, 21: 17, 23: 22 } },
};

export function chapterFromStage(stage: CampaignStageDefinition): Chapter {
    const mapType = stage.mapType || 'solo';
    if (mapType !== 'solo' && mapType !== 'coop') throw new Error(`未知地图类型：${mapType}`);
    const encounter = mapType === 'solo' ? soloEncounters[stage.id] : undefined;
    return {
        mapType,
        id: stage.id,
        name: stage.name,
        repeatRewards: stage.repeatClearRewards,
        duration: stage.durationMs / 1000,
        bossMonsterId: stage.bossMonsterId,
        bossFirstWarning: stage.bossFirstWarningMs / 1000,
        bossWarning: stage.bossWarningMs / 1000,
        bossRecovery: stage.bossRecoveryMs / 1000,
        encounter: encounter?.bossMonsterId === stage.bossMonsterId ? encounter : undefined,
        waves: stage.waves.map(({ atMs, intervalMs, amount, monsterId }) => ({
            at: atMs / 1000, interval: intervalMs / 1000, amount, monsterId,
        })),
    };
}

export const arenaWidth = 400;
export const arenaHeight = 530;

export type Point = { x: number; y: number };
type PickupKind = 'chest' | 'magnet' | 'bomb' | 'heal';
export type FieldPickup = Point & { kind: PickupKind; availableAt?: number };
const fieldSupply: readonly (FieldPickup & { at: number })[] = [
    { kind: 'magnet', at: 0.27, x: -112, y: 84 },
    { kind: 'heal', at: 0.53, x: 112, y: -91 },
    { kind: 'bomb', at: 0.80, x: 0, y: 132 },
];
const fieldPickupReach = 20;
const eliteChestXp = 5;
const eliteChestGrace = 0.45;

export type EnemyKind = 'walker' | 'runner' | 'brute' | 'spitter' | 'charger' | 'splitter' | 'boss';
const ordinaryKinds = new Set<string>(['walker', 'runner', 'brute', 'spitter', 'charger', 'splitter']);
const enemyLimit = 150;
const chargeDistance = 156;
const chargeSpeed = 530;
const spitRange = 152;
const spitSpeed = 220;
const spitLifetime = 1.1;
const spitRadius = 6;

export type Enemy = Point & {
    monsterId: number; kind: EnemyKind; hp: number; maxHP: number; radius: number;
    elite?: boolean;
    frozenUntil?: number; hitAt?: number; impactX?: number; impactY?: number;
    walk?: number; moving?: boolean; facing?: number; born?: number;
    windupAt?: number; strikeAt?: number; swipeAt?: number; readyAt?: number; aim?: Point;
    attackTarget?: Point; chargeHits?: Set<number>;
};
export const meleeHalfAngle = Math.PI / 3;
export const meleeReach = (radius: number): number => radius + 14;
type Crystal = Point & { xp: number };
type Bullet = Point & { dx: number; dy: number; damage: number; remaining: number; side?: boolean; hits?: Set<Enemy>; hitLimit?: number; scatter?: boolean };
type EnemyBullet = Point & { aim: Point; radius: number; damage: number; remaining: number };

export type SkillId = 'shot' | 'chain' | 'frost' | 'orbit' | 'aura' | 'meteor' | 'split' | 'shield' |
    'power' | 'rate' | 'speed' | 'vitality' | 'magnet' | 'rail' | 'fire' | 'returnBlade';
export type Skill = BattleSkillDefinition & { id: SkillId };

export type WeaponEvolution = {
    id: 'stormMatrix' | 'inferno';
    weaponId: SkillId;
    passiveId: SkillId;
    name: string;
    description: string;
};

const weaponEvolutions: readonly WeaponEvolution[] = [
    { id: 'stormMatrix', weaponId: 'chain', passiveId: 'rate', name: '雷暴矩阵', description: '闪电从命中点分岔，跳得更远并命中更多敌人' },
    { id: 'inferno', weaponId: 'fire', passiveId: 'power', name: '炼狱火海', description: '火区范围更大、持续更久，灼烧频率翻倍' },
];
const weaponSlotLimit = 3;
const passiveSlotLimit = 3;

const Attr = { health: 1, attack: 2, moveSpeed: 3, fireIntervalMs: 4, pickupRange: 5, armor: 6 } as const;
const bps = 10_000;
const seconds = (ms: number): number => ms / 1000;

export type EffectKind = 'shot' | 'hit' | 'kill' | 'pickup' | 'hurt' | 'upgrade' | 'evolution' | 'boss' |
    'chain' | 'frost' | 'orbit' | 'aura' | 'meteor' | 'shield' | 'slam' | 'claw' | 'dust' | 'wave' | 'combo' | 'rail' | 'fire' | 'acid' | 'charge' | 'hatch' |
    'elite' | PickupKind;
export type HitSource = 'shot' | 'split' | 'chain' | 'frost' | 'orbit' | 'aura' | 'meteor' | 'rail' | 'fire' | 'returnBlade' | 'bomb';
export type BattleEffect = Point & {
    kind: EffectKind; start: number; duration: number;
    end?: Point; radius?: number; amount?: number; enemyKind?: EnemyKind; source?: HitSource;
    evolution?: WeaponEvolution;
};
export type Warning = Point & { radius: number; start: number; end: number };
type BossWarning = Warning & { origin?: Point };
type FireZone = Warning & { nextTick: number; tick: number; damage: number };
type ReturningBlade = Point & {
    previous: Point; destination: Point; radius: number; damage: number; speed: number;
    returning: boolean; hits: Set<Enemy>;
};
export type EnemyWarning = Warning & { origin: Point; kind: 'spitter' | 'charger' };

function isMinorEffect(effect: BattleEffect): boolean {
    return effect.kind === 'hit' || effect.kind === 'dust' || effect.kind === 'pickup' ||
        (effect.kind === 'kill' && effect.enemyKind !== 'boss');
}

function segmentGap(point: Point, from: Point, to: Point): number {
    const dx = to.x - from.x;
    const dy = to.y - from.y;
    const lengthSquared = dx * dx + dy * dy;
    const fraction = lengthSquared ? Math.max(0, Math.min(1, ((point.x - from.x) * dx + (point.y - from.y) * dy) / lengthSquared)) : 0;
    return Math.hypot(point.x - from.x - dx * fraction, point.y - from.y - dy * fraction);
}

function arenaPoint(point: Point, margin: number): Point {
    const maxX = arenaWidth / 2 - margin;
    const maxY = arenaHeight / 2 - margin;
    return { x: Math.max(-maxX, Math.min(maxX, point.x)), y: Math.max(-maxY, Math.min(maxY, point.y)) };
}

function arenaRayEnd(origin: Point, target: Point, fallbackX: number): Point {
    const dx = target.x - origin.x;
    const dy = target.y - origin.y;
    const length = Math.hypot(dx, dy);
    const x = length ? dx / length : fallbackX;
    const y = length ? dy / length : 0;
    const toX = x ? (Math.sign(x) * arenaWidth / 2 - origin.x) / x : Infinity;
    const toY = y ? (Math.sign(y) * arenaHeight / 2 - origin.y) / y : Infinity;
    const reach = Math.min(toX, toY);
    return { x: origin.x + x * reach, y: origin.y + y * reach };
}

function distance(a: Point, b: Point): number {
    return Math.hypot(a.x - b.x, a.y - b.y);
}

function moveToward(point: Point, target: Point, by: number, gap: number): void {
    if (gap > 0) {
        const fraction = Math.min(1, by / gap);
        point.x += (target.x - point.x) * fraction;
        point.y += (target.y - point.y) * fraction;
    }
}

type Ranger = Point & {
    hp: number; maxHP: number; walk: number; moveX: number; moveY: number;
    aimX: number; aimY: number; facing: number; shotAt: number; hitAt: number; impactX: number; impactY: number;
};

class Fighter {
    readonly player: Ranger;
    readonly attributes: Record<number, number>;
    readonly ranks: Partial<Record<SkillId, number>> = {};
    readonly evolvedWeapons = new Set<SkillId>();
    readonly orbitHits = new WeakMap<Enemy, number>();
    readonly cooldowns: Partial<Record<SkillId, number>> = {};
    bullets: Bullet[] = [];
    meteors: (Warning & { damage: number })[] = [];
    fireZone?: FireZone;
    returnBlade?: ReturningBlade;
    nextDust = 0;
    level = 1;
    xp = 0;
    nextXP: number;
    choices: Skill[] = [];
    upgradeToken = 0;
    shieldUntil = 0;
    hurtFlash = 0;
    fireRateScale = 1;
    fireTimer = 0;

    constructor(setup: CampaignBattleSetup, x: number, facing: number) {
        this.attributes = { ...setup.initialAttributes };
        const hp = this.attributes[Attr.health];
        this.player = { x, y: 0, hp, maxHP: hp, walk: 0, moveX: 0, moveY: 0,
            aimX: facing, aimY: 0, facing, shotAt: -Infinity, hitAt: -Infinity, impactX: 0, impactY: 0 };
        this.nextXP = setup.progression!.initialXp;
    }
}

export class Battle {
    private readonly fighters: readonly Fighter[];
    private active: Fighter;
    readonly players: readonly Ranger[];
    enemies: Enemy[] = [];
    enemyBullets: EnemyBullet[] = [];
    crystals: Crystal[] = [];
    pickups: FieldPickup[] = [];
    phase: 'playing' | 'upgrade' | 'won' | 'lost' = 'playing';
    time = 0;
    kills = 0;
    private streak = 0;
    private streakUntil = 0;
    private waveIntroduced = false;
    private waveBatch = 0;
    private eliteSpawned = false;
    private nextSupply = 0;
    effects: BattleEffect[] = [];
    damageEvents: BattleEffect[] = [];
    bossWarning?: BossWarning;
    private nextBossStrike = Infinity;
    private bossStrikes = 0;
    readonly weaponAttack?: CampaignBattleSetup['weaponAttack'];
    private readonly progression: NonNullable<CampaignBattleSetup['progression']>;
    private readonly skills = new Map<SkillId, Skill>();
    private readonly monsters = new Map<number, BattleMonsterDefinition>();
    private readonly splitChild?: BattleMonsterDefinition;
    private nextSpawn = 0;
    private waveIndex = 0;
    private bossSpawned = false;

    constructor(readonly chapter: Chapter, setup: CampaignBattleSetup, private readonly random = Math.random, partySize: 1 | 2 = 1) {
        if (!setup.progression || setup.progression.initialXp <= 0 || !(setup.initialAttributes[Attr.health] > 0)) {
            throw new Error('开战属性或成长配置缺失');
        }
        this.progression = setup.progression;
        this.weaponAttack = setup.weaponAttack;
        this.fighters = partySize === 2 ? [new Fighter(setup, -35, 1), new Fighter(setup, 35, -1)] : [new Fighter(setup, 0, 1)];
        this.active = this.fighters[0];
        this.players = this.fighters.map(fighter => fighter.player);
        for (const skill of setup.skills) {
            const id = skill.code as SkillId;
            this.skills.set(id, { ...skill, id });
        }
        for (const monster of setup.monsters) {
            this.monsters.set(monster.id, monster);
            if (monster.kind === 'runner' && (!this.splitChild || monster.id < this.splitChild.id)) this.splitChild = monster;
        }
        if (!this.skills.has('shot')) throw new Error('开战技能配置缺失');
        if (this.monsters.get(chapter.bossMonsterId)?.kind !== 'boss') {
            throw new Error(`第 ${chapter.id} 关的首领配置无效：${chapter.bossMonsterId}`);
        }
        for (const { monsterId } of chapter.waves) {
            const monster = this.monsters.get(monsterId);
            if (!monster || !ordinaryKinds.has(monster.kind)) {
                throw new Error(`第 ${chapter.id} 关的普通怪配置无效：${monsterId}`);
            }
        }
    }

    get player(): Ranger { return this.active.player; }
    get bullets(): Bullet[] { return this.fighters.flatMap(fighter => fighter.bullets); }
    get meteors(): (Warning & { damage: number })[] { return this.fighters.flatMap(fighter => fighter.meteors); }
    get fireZones(): FireZone[] { return this.fighters.flatMap(fighter => fighter.fireZone ? [fighter.fireZone] : []); }
    get returningBlades(): ReturningBlade[] { return this.fighters.flatMap(fighter => fighter.returnBlade ? [fighter.returnBlade] : []); }
    get enemyWarnings(): EnemyWarning[] {
        return this.enemies.flatMap(enemy => {
            if ((enemy.kind !== 'spitter' && enemy.kind !== 'charger') ||
                !enemy.attackTarget || enemy.strikeAt === undefined || enemy.windupAt === undefined) return [];
            return [{
                ...enemy.attackTarget, start: enemy.windupAt, end: enemy.strikeAt,
                radius: enemy.kind === 'spitter' ? spitRadius : enemy.radius + 6,
                origin: enemy, kind: enemy.kind,
            }];
        });
    }
    get level(): number { return this.active.level; }
    get xp(): number { return this.active.xp; }
    set xp(value: number) { this.active.xp = value; }
    get nextXP(): number { return this.active.nextXP; }
    get choices(): Skill[] { return this.active.choices; }
    get upgradeToken(): number { return this.active.upgradeToken; }
    get ranks(): Partial<Record<SkillId, number>> { return this.active.ranks; }

    get buildSlots(): { weapons: number; weaponLimit: number; passives: number; passiveLimit: number } {
        let weapons = 0;
        let passives = 0;
        for (const { id, category } of this.skills.values()) {
            if (!this.rank(id)) continue;
            if (category === 'passive') passives++;
            else if (category === 'weapon' || category === 'defense') weapons++;
        }
        return { weapons, weaponLimit: weaponSlotLimit, passives, passiveLimit: passiveSlotLimit };
    }

    skillName(id: SkillId): string { return this.skills.get(id)?.name ?? id; }

    evolutionFor(id: SkillId): WeaponEvolution | undefined {
        return weaponEvolutions.find(recipe => (recipe.weaponId === id || recipe.passiveId === id) &&
            this.skills.has(recipe.weaponId) && this.skills.has(recipe.passiveId));
    }

    isEvolved(id: SkillId): boolean { return this.active.evolvedWeapons.has(id); }

    tryEvolveFromElite(): WeaponEvolution | undefined {
        const slots = this.fighters.map((_, slot) => slot);
        const collector = this.fighters.indexOf(this.active);
        for (const slot of [collector, ...slots.filter(slot => slot !== collector)]) {
            const evolution = this.asPlayer(slot, () => {
                if (this.player.hp <= 0) return undefined;
                const recipe = weaponEvolutions.find(({ weaponId, passiveId }) => {
                    const rank = this.rank(weaponId);
                    return rank > 0 && rank === this.skills.get(weaponId)?.maxRank &&
                        this.rank(passiveId) > 0 && !this.isEvolved(weaponId);
                });
                if (!recipe) return undefined;
                this.active.evolvedWeapons.add(recipe.weaponId);
                this.active.cooldowns[recipe.weaponId] = this.time;
                if (recipe.weaponId === 'fire') this.active.fireZone = undefined;
                this.emit('evolution', this.player, 2.2, { evolution: recipe });
                return recipe;
            });
            if (evolution) return evolution;
        }
        return undefined;
    }

    asPlayer<T>(slot: number, fn: () => T): T {
        const previous = this.active;
        this.active = this.fighters[slot];
        try { return fn(); } finally { this.active = previous; }
    }

    private forAlive(fn: (slot: number) => void): void {
        this.fighters.forEach((fighter, slot) => {
            if (fighter.player.hp > 0) this.asPlayer(slot, () => fn(slot));
        });
    }

    private nearestPlayer(point: Point): Ranger | undefined {
        let target: Ranger | undefined;
        let best = Infinity;
        for (const player of this.players) {
            if (player.hp <= 0) continue;
            const gap = distance(point, player);
            if (gap < best) { best = gap; target = player; }
        }
        return target;
    }

    private stat(id: number): number { return this.active.attributes[id] ?? 0; }

    private param(id: SkillId, key: string): number { return this.skills.get(id)?.params[key] ?? 0; }

    private applyAttributes(delta: Record<number, number>, times: number, heal?: number): void {
        for (const [id, value] of Object.entries(delta)) {
            this.active.attributes[Number(id)] = this.stat(Number(id)) + value * times;
        }
        const gainedHealth = this.stat(Attr.health) - this.player.maxHP;
        this.player.maxHP = this.stat(Attr.health);
        this.player.hp = Math.min(this.player.maxHP, this.player.hp + (heal ?? gainedHealth));
    }

    private skillDamage(id: SkillId, rank = this.rank(id)): number {
        const p = (key: string) => this.param(id, key);
        return Math.round(p('damage') + p('damagePerRank') * rank +
            this.stat(Attr.attack) * (p('attackBps') + p('attackPerRankBps') * rank) / bps);
    }

    get combo(): number { return this.time < this.streakUntil ? this.streak : 0; }

    rank(id: SkillId): number { return Math.min(this.ranks[id] ?? 0, this.skills.get(id)?.maxRank ?? 0); }

    get shieldReady(): boolean { return this.rank('shield') > 0 && this.time >= this.active.shieldUntil; }

    get blades(): Point[] {
        const count = this.rank('orbit') ? this.rank('orbit') + this.param('orbit', 'extraCount') : 0;
        return Array.from({ length: count }, (_, i) => {
            const angle = this.time * this.param('orbit', 'rotationMilli') / 1000 + i * 2 * Math.PI / count;
            return { x: this.player.x + Math.cos(angle) * this.param('orbit', 'radius'), y: this.player.y + Math.sin(angle) * this.param('orbit', 'radius') };
        });
    }

    step(dt: number, dx: number, dy: number): void {
        this.stepParty(dt, [{ x: dx, y: dy }]);
    }

    private movePlayer(dt: number, dx: number, dy: number): void {
        const norm = Math.max(1, Math.hypot(dx, dy));
        const distanceMoved = this.stat(Attr.moveSpeed) * dt / norm;
        const maxX = arenaWidth / 2 - 13;
        const maxY = arenaHeight / 2 - 13;
        const oldX = this.player.x;
        const oldY = this.player.y;
        this.player.x = Math.max(-maxX, Math.min(maxX, this.player.x + dx * distanceMoved));
        this.player.y = Math.max(-maxY, Math.min(maxY, this.player.y + dy * distanceMoved));

        this.player.moveX = this.player.x - oldX;
        this.player.moveY = this.player.y - oldY;
        const travel = Math.hypot(this.player.moveX, this.player.moveY);
        this.player.walk += travel;
        if (travel > 0.01 && this.time >= this.active.nextDust) {
            this.active.nextDust = this.time + 0.11;
            this.emit('dust', { x: oldX, y: oldY - 9 }, 0.27, { radius: 10 });
        }
    }

    stepParty(dt: number, movements: readonly Point[]): void {
        if (this.phase !== 'playing') return;
        this.time += dt;
        this.effects = this.effects.filter(effect => this.time < effect.start + effect.duration);
        this.damageEvents = this.damageEvents.filter(event => this.time < event.start + event.duration);
        this.forAlive(slot => {
            const { x, y } = movements[slot] ?? { x: 0, y: 0 };
            this.movePlayer(dt, x, y);
        });
        this.spawnWave();
        this.collectFieldPickups();
        this.fighters.forEach((fighter, slot) => this.asPlayer(slot, () => {
            const movement = movements[slot];
            const moving = movement !== undefined && (movement.x !== 0 || movement.y !== 0);
            this.attack(dt, fighter.player.hp > 0, moving);
            fighter.hurtFlash = Math.max(0, fighter.hurtFlash - dt);
        }));
        this.updateEnemyBullets(dt);
        const survivors: Enemy[] = [];
        const splits: Enemy[] = [];
        let bossXp: number | undefined;
        for (const enemy of this.enemies) {
            if (enemy.hp <= 0) {
                this.kills++;
                this.streak = this.combo + 1;
                this.streakUntil = this.time + 2.6;
                if (this.streak === 3 || this.streak === 6 || (this.streak >= 10 && this.streak % 5 === 0)) {
                    this.emit('combo', enemy, 1.05, { amount: this.streak });
                }
                this.emit('kill', enemy, enemy.kind === 'boss' || enemy.elite ? 1 : 0.38, { radius: enemy.radius, enemyKind: enemy.kind });
                const { xp } = this.monsters.get(enemy.monsterId)!;
                if (enemy.kind === 'splitter') splits.push(enemy);
                if (enemy.kind === 'boss') bossXp = xp;
                else {
                    if (xp > 0) this.crystals.push({ x: enemy.x, y: enemy.y, xp });
                    if (enemy.elite) this.pickups.push({
                        ...arenaPoint(enemy, 18), kind: 'chest', availableAt: this.time + eliteChestGrace,
                    });
                }
                continue;
            }
            const target = this.nearestPlayer(enemy);
            if (target) this.updateEnemy(enemy, dt, target);
            survivors.push(enemy);
        }
        this.enemies = survivors;
        const child = this.splitChild;
        if (child) {
            for (const parent of splits) {
                this.emit('hatch', parent, 0.46, { radius: parent.radius + 12 });
                const angle = (parent.aim ? Math.atan2(parent.aim.y, parent.aim.x) : 0) + Math.PI / 2;
                for (const side of [-1, 1]) {
                    if (this.enemies.length >= enemyLimit) break;
                    const offset = child.radius * 1.65 * side;
                    this.enemies.push(this.makeEnemy(child, arenaPoint({
                        x: parent.x + Math.cos(angle) * offset, y: parent.y + Math.sin(angle) * offset,
                    }, child.radius)));
                }
            }
        }
        if (bossXp !== undefined) this.bossWarning = undefined;
        else this.bossAttack();
        if (this.players.every(player => player.hp === 0)) {
            this.phase = 'lost';
            return;
        }
        if (bossXp !== undefined) {
            const xp = bossXp;
            this.forAlive(() => { this.xp += xp; });
            this.phase = 'won';
            return;
        }
        this.crystals = this.crystals.filter(crystal => {
            const target = this.nearestPlayer(crystal)!;
            const gap = distance(crystal, target);
            if (gap <= 15) {
                this.forAlive(() => { this.xp += crystal.xp; });
                this.emit('pickup', crystal, 0.28, { end: { ...target } });
                return false;
            }
            const slot = this.players.indexOf(target);
            if (gap < this.asPlayer(slot, () => this.stat(Attr.pickupRange))) moveToward(crystal, target, 270 * dt, gap);
            return true;
        });
        this.forAlive(() => this.offerUpgrade());
    }

    private collectFieldPickups(): void {
        const bombRadius = this.progression.modifiers?.bombRadius ?? 112;
        const bombDamage = this.progression.modifiers?.bombDamage ?? 92;
        this.pickups = this.pickups.filter(pickup => {
            if (pickup.availableAt !== undefined && this.time < pickup.availableAt) return true;
            const target = this.nearestPlayer(pickup);
            if (!target || distance(pickup, target) > fieldPickupReach) return true;
            const slot = this.players.indexOf(target);
            const { kind } = pickup;
            if (kind === 'magnet') {
                const xp = this.crystals.reduce((total, crystal) => total + crystal.xp, 0);
                this.crystals = [];
                this.forAlive(() => { this.xp += xp; });
            } else if (kind === 'heal') {
                if (target.hp >= target.maxHP) return true;
                target.hp = Math.min(target.maxHP, target.hp + Math.ceil(target.maxHP * 0.30));
            } else if (kind === 'bomb') {
                this.asPlayer(slot, () => {
                    for (const enemy of this.enemies) {
                        if (distance(pickup, enemy) <= bombRadius + enemy.radius) this.hit(enemy, bombDamage, 'bomb');
                    }
                });
            } else if (!this.asPlayer(slot, () => this.tryEvolveFromElite())) {
                this.forAlive(() => { this.xp += eliteChestXp; });
            }
            this.emit(kind, pickup, 0.7, { radius: kind === 'bomb' ? bombRadius : 48 });
            return false;
        });
    }

    private updateEnemyBullets(dt: number): void {
        this.enemyBullets = this.enemyBullets.filter(bullet => {
            const travel = Math.min(dt, bullet.remaining) * spitSpeed;
            const { aim } = bullet;
            const hitRadius = bullet.radius + 9;
            let hitSlot = -1;
            let hitDistance = Infinity;
            for (const [slot, player] of this.players.entries()) {
                if (player.hp <= 0) continue;
                const dx = player.x - bullet.x;
                const dy = player.y - bullet.y;
                const lateral = dx * aim.y - dy * aim.x;
                if (Math.abs(lateral) > hitRadius) continue;
                // 用弹道穿过碰撞圆的入点确定最先命中的玩家。
                const along = dx * aim.x + dy * aim.y;
                const halfChord = Math.sqrt(Math.max(0, hitRadius ** 2 - lateral ** 2));
                const entry = Math.max(0, along - halfChord);
                if (along + halfChord < 0 || entry > travel || entry >= hitDistance) continue;
                hitSlot = slot;
                hitDistance = entry;
            }
            if (hitSlot >= 0) {
                this.asPlayer(hitSlot, () => this.hurt(bullet.damage, bullet));
                this.emit('acid', { x: bullet.x + aim.x * hitDistance, y: bullet.y + aim.y * hitDistance }, 0.32, { radius: 14 });
                return false;
            }
            bullet.x += aim.x * travel;
            bullet.y += aim.y * travel;
            bullet.remaining -= dt;
            return bullet.remaining > 0 && Math.abs(bullet.x) <= arenaWidth / 2 + bullet.radius &&
                Math.abs(bullet.y) <= arenaHeight / 2 + bullet.radius;
        });
    }

    private updateEnemy(enemy: Enemy, dt: number, target: Ranger): void {
        const stats = this.monsters.get(enemy.monsterId)!;
        const gap = distance(enemy, target);
        const reach = enemy.kind === 'spitter' ? spitRange : enemy.kind === 'charger' ? 132 : enemy.radius + 9;
        enemy.moving = false;
        const chargeHits = enemy.chargeHits;
        if (chargeHits && enemy.attackTarget) {
            const from = { x: enemy.x, y: enemy.y };
            const travel = distance(enemy, enemy.attackTarget);
            moveToward(enemy, enemy.attackTarget, chargeSpeed * dt, travel);
            enemy.walk = (enemy.walk ?? 0) + Math.min(travel, chargeSpeed * dt);
            enemy.moving = true;
            this.forAlive(slot => {
                if (chargeHits.has(slot) || segmentGap(this.player, from, enemy) > enemy.radius + 6) return;
                chargeHits.add(slot);
                this.hurt(stats.damage, from);
            });
            if (travel <= chargeSpeed * dt) {
                enemy.attackTarget = undefined;
                enemy.chargeHits = undefined;
                enemy.readyAt = this.time + seconds(stats.recoveryMs);
            }
            return;
        }
        if (enemy.kind === 'boss' && this.bossWarning) {
            enemy.strikeAt = undefined;
            return;
        }
        if (enemy.strikeAt !== undefined) {
            if (this.time < enemy.strikeAt) return;
            enemy.strikeAt = undefined;
            enemy.swipeAt = this.time;
            enemy.readyAt = this.time + seconds(stats.recoveryMs);
            const mark = enemy.attackTarget;
            const aim = enemy.aim ?? { x: 1, y: 0 };
            if (enemy.kind === 'spitter') {
                enemy.attackTarget = undefined;
                this.enemyBullets.push({
                    x: enemy.x, y: enemy.y, aim, radius: spitRadius, damage: stats.damage, remaining: spitLifetime,
                });
                return;
            }
            if (enemy.kind === 'charger' && mark) {
                enemy.chargeHits = new Set();
                this.emit('charge', enemy, 0.43, { end: mark, radius: enemy.radius + 6 });
                return;
            }
            this.emit('claw', enemy, 0.32, { end: { x: enemy.x + aim.x * reach, y: enemy.y + aim.y * reach },
                radius: meleeReach(enemy.radius), enemyKind: enemy.kind });
            // 前摇时锁定出手方向；绕到怪物身后也能闪避。
            this.forAlive(() => {
                const gap = distance(enemy, this.player);
                const toward = (this.player.x - enemy.x) * aim.x + (this.player.y - enemy.y) * aim.y;
                if (gap <= meleeReach(enemy.radius) && toward >= gap * Math.cos(meleeHalfAngle)) this.hurt(stats.damage, enemy);
            });
            return;
        }
        if (this.time - (enemy.swipeAt ?? -Infinity) < 0.15) return;
        const dx = target.x - enemy.x;
        const dy = target.y - enemy.y;
        if (Math.abs(dx) > 0.5) enemy.facing = Math.sign(dx);
        if (gap > reach) {
            const slow = this.time < (enemy.frozenUntil ?? 0) ? stats.chilledSpeedBps / bps : 1;
            const by = Math.min(gap, stats.speed * slow * dt);
            moveToward(enemy, target, by, gap);
            enemy.walk = (enemy.walk ?? 0) + by;
            enemy.moving = true;
        } else if (this.time >= (enemy.readyAt ?? 0)) {
            enemy.windupAt = this.time;
            enemy.strikeAt = this.time + seconds(stats.windupMs);
            enemy.aim = gap > 0 ? { x: dx / gap, y: dy / gap } : { x: enemy.facing ?? 1, y: 0 };
            if (enemy.kind === 'spitter') enemy.attackTarget = {
                x: enemy.x + enemy.aim.x * spitSpeed * spitLifetime,
                y: enemy.y + enemy.aim.y * spitSpeed * spitLifetime,
            };
            if (enemy.kind === 'charger') enemy.attackTarget = arenaPoint({
                x: enemy.x + enemy.aim.x * chargeDistance, y: enemy.y + enemy.aim.y * chargeDistance,
            }, enemy.radius);
        }
    }

    choose(id: SkillId): void {
        if (this.phase !== 'upgrade' || !this.choices.some((choice) => choice.id === id)) return;
        const skill = this.skills.get(id)!;
        this.ranks[id] = this.rank(id) + 1;
        this.applyAttributes(skill.attributes, 1, skill.params.heal);
        this.active.fireRateScale *= 1 - this.param(id, 'fireReductionBps') / bps;
        this.emit('upgrade', this.player, 0.65);
        this.active.choices = [];
        this.offerUpgrade();
        if (this.fighters.every(fighter => !fighter.choices.length)) this.phase = 'playing';
    }

    private offerUpgrade(): void {
        if (this.xp < this.nextXP) return;
        const { weapons, weaponLimit, passives, passiveLimit } = this.buildSlots;
        const available = Array.from(this.skills.values()).filter(({ id, category, maxRank }) => {
            const rank = this.rank(id);
            if (rank >= maxRank || category === 'basic') return false;
            return rank > 0 || (category === 'passive' ? passives < passiveLimit : weapons < weaponLimit);
        });
        const increment = this.progression.xpPerLevel;
        const cost = (levels: number) => levels * this.nextXP + increment * levels * (levels - 1) / 2;
        const choiceInterval = this.fighters.length === 2 ? Math.max(1, this.progression.coopSkillChoiceInterval ?? 1) : 1;
        // 首次在 2 级选技能，之后按配置间隔安排。
        const levelsUntilChoice = this.level === 1 ? 1 : choiceInterval - (this.level - 2) % choiceInterval;
        let upper = Math.floor(this.xp / this.nextXP);
        if (available.length) upper = Math.min(upper, levelsUntilChoice);
        let levels = 1;
        while (levels < upper) {
            const middle = Math.ceil((levels + upper) / 2);
            if (cost(middle) <= this.xp) levels = middle;
            else upper = middle - 1;
        }
        this.xp -= cost(levels);
        this.active.nextXP += levels * increment;
        this.active.level += levels;
        this.applyAttributes(this.progression.attributes, levels);
        if (!available.length || levels < levelsUntilChoice) return;
        this.active.choices = [];
        const draw = (pool: Skill[]) => {
            if (!pool.length) return;
            const selected = pool[Math.floor(this.random() * pool.length)];
            this.choices.push(selected);
            available.splice(available.indexOf(selected), 1);
        };
        draw(available.filter(skill => skill.category !== 'passive'));
        const passive = available.filter(skill => skill.category === 'passive');
        const ingredients = passive.filter(({ id }) => {
            const recipe = this.evolutionFor(id);
            return recipe && this.rank(recipe.weaponId) > 0 && this.rank(id) === 0;
        });
        draw(ingredients.length ? ingredients : passive);
        const canEvolve = ({ id }: Skill) => this.evolutionFor(id)?.weaponId === id;
        const starters = this.chapter.mapType === 'solo' && this.level === 2 && !this.choices.some(canEvolve)
            ? available.filter(canEvolve) : [];
        draw(starters.length ? starters : available.filter(skill => skill.category !== 'passive' && this.rank(skill.id) > 0));
        while (this.choices.length < 3 && available.length) {
            draw(available);
        }
        this.active.upgradeToken++;
        this.phase = 'upgrade';
    }

    private spawnWave(): void {
        if (this.time >= this.chapter.duration) {
            if (!this.bossSpawned) {
                this.bossSpawned = true;
                const boss = this.spawn(this.chapter.bossMonsterId);
                this.nextBossStrike = this.time + this.chapter.bossFirstWarning;
                this.emit('boss', boss, 1.25);
            }
            return;
        }
        const { duration, encounter, waves } = this.chapter;
        if (encounter) {
            while (this.nextSupply < fieldSupply.length && this.time >= duration * fieldSupply[this.nextSupply].at) {
                const { kind, x, y } = fieldSupply[this.nextSupply++];
                this.pickups.push({ kind, x, y });
            }
            const elite = this.monsters.get(encounter.eliteMonsterId);
            if (!this.eliteSpawned && this.time >= duration * encounter.eliteAt && this.enemies.length < enemyLimit &&
                elite && ordinaryKinds.has(elite.kind)) {
                this.eliteSpawned = true;
                const enemy = this.spawn(elite.id);
                enemy.elite = true;
                enemy.hp = enemy.maxHP = Math.ceil(elite.health * (this.progression.modifiers?.eliteHealthBps ?? 30000) / bps);
                this.emit('elite', enemy, 1.4, { radius: enemy.radius });
            }
        }
        while (waves[this.waveIndex + 1]?.at <= this.time) {
            this.waveIndex++;
            this.nextSpawn = this.time;
            this.waveIntroduced = false;
            this.waveBatch = 0;
        }
        if (this.time < this.nextSpawn) return;
        const wave = waves[this.waveIndex];
        if (!wave || this.time < wave.at) return;
        if (!this.waveIntroduced && wave.amount > 0) {
            this.waveIntroduced = true;
            this.emit('wave', { x: 0, y: 0 }, 1.25, { amount: this.waveIndex + 1 });
        }
        this.nextSpawn = this.time + wave.interval;
        this.waveBatch++;
        const companionId = encounter?.waveCompanions[wave.monsterId];
        const companion = companionId === undefined ? undefined : this.monsters.get(companionId);
        const mixed = wave.amount > 0 && this.waveBatch % 2 === 0 && companion && ordinaryKinds.has(companion.kind);
        const amount = mixed ? Math.max(2, wave.amount) : wave.amount;
        for (let i = 0; i < amount && this.enemies.length < enemyLimit; i++) {
            this.spawn(mixed && i === 1 ? companion.id : wave.monsterId);
        }
    }

    private spawn(monsterId: number): Enemy {
        const stats = this.monsters.get(monsterId)!;
        const side = Math.floor(this.random() * 4);
        const along = this.random() - 0.5;
        const enemy = this.makeEnemy(stats, {
            x: side < 2 ? (side === 0 ? -1 : 1) * (arenaWidth / 2 - stats.radius) : along * (arenaWidth - 2 * stats.radius),
            y: side >= 2 ? (side === 2 ? -1 : 1) * (arenaHeight / 2 - stats.radius) : along * (arenaHeight - 2 * stats.radius),
        });
        // 贴边走位时让怪从对侧进入，避免直接刷在角色身上。
        if (this.players.some(player => player.hp > 0 && distance(enemy, player) < 105)) {
            enemy.x = -enemy.x;
            enemy.y = -enemy.y;
        }
        this.enemies.push(enemy);
        return enemy;
    }

    private makeEnemy(stats: BattleMonsterDefinition, position: Point): Enemy {
        return { ...position, monsterId: stats.id, kind: stats.kind as EnemyKind,
            hp: stats.health, maxHP: stats.health, radius: stats.radius, born: this.time };
    }

    private emit(kind: EffectKind, point: Point, duration: number, details: Partial<Pick<BattleEffect, 'end' | 'radius' | 'amount' | 'enemyKind' | 'source' | 'evolution'>> = {}): void {
        const effect = { kind, x: point.x, y: point.y, start: this.time, duration, ...details };
        if (kind === 'hit' || kind === 'hurt') this.damageEvents.push(effect);
        if (this.effects.length >= 128) {
            const minor = this.effects.findIndex(isMinorEffect);
            if (minor >= 0) this.effects.splice(minor, 1);
            else if (isMinorEffect(effect)) return;
            else this.effects.shift();
        }
        this.effects.push(effect);
    }

    private hit(enemy: Enemy, damage: number, source: HitSource): void {
        if (enemy.hp <= 0 || damage <= 0) return;
        const amount = Math.min(enemy.hp, damage);
        enemy.hp -= damage;
        enemy.hitAt = this.time;
        const angle = Math.atan2(enemy.y - this.player.y, enemy.x - this.player.x);
        enemy.impactX = Math.cos(angle);
        enemy.impactY = Math.sin(angle);
        this.emit('hit', enemy, 0.74, { amount, source });
    }

    private hurt(amount: number, source: Point): void {
        if (this.active.hurtFlash > 0 || amount <= 0) return;
        if (this.shieldReady) {
            this.active.shieldUntil = this.time + seconds(this.param('shield', 'cooldownMs') - this.rank('shield') * this.param('shield', 'cooldownReductionMs'));
            this.active.hurtFlash = 0.25;
            this.emit('shield', this.player, 0.5, { radius: 42 });
            return;
        }
        amount = Math.min(this.player.hp, Math.max(1, amount - this.stat(Attr.armor)));
        this.player.hp -= amount;
        if (!this.player.hp) this.player.moveX = this.player.moveY = 0;
        this.active.hurtFlash = 0.48;
        const angle = Math.atan2(this.player.y - source.y, this.player.x - source.x);
        this.player.hitAt = this.time;
        this.player.impactX = Math.cos(angle);
        this.player.impactY = Math.sin(angle);
        this.emit('hurt', this.player, 0.32, { amount });
    }

    private bossAttack(): void {
        const boss = this.enemies.find(enemy => enemy.kind === 'boss');
        if (!boss) return;
        const stats = this.monsters.get(boss.monsterId)!;
        const target = this.nearestPlayer(boss);
        if (target && this.time >= this.nextBossStrike && !this.bossWarning) {
            const pattern = this.chapter.encounter?.bossPattern;
            const lineAttack = pattern === 'line' || (pattern === 'alternate' && this.bossStrikes % 2 === 1);
            const timing = { start: this.time, end: this.time + this.chapter.bossWarning };
            if (lineAttack) {
                const origin = { x: boss.x, y: boss.y };
                const end = arenaRayEnd(origin, target, boss.facing ?? 1);
                this.bossWarning = { ...end, ...timing, origin, radius: 23 };
            } else {
                this.bossWarning = { x: target.x, y: target.y,
                    radius: stats.slamRadius + this.chapter.id * stats.slamRadiusPerStage, ...timing };
            }
        }
        const warning = this.bossWarning;
        if (!warning || this.time < warning.end) return;
        const { origin, radius } = warning;
        if (origin) this.emit('charge', origin, 0.58, { end: warning, radius });
        else this.emit('slam', warning, 0.58, { radius });
        this.forAlive(() => {
            const gap = origin ? segmentGap(this.player, origin, warning) : distance(warning, this.player);
            if (gap <= radius + 9) this.hurt(stats.slamDamage + this.chapter.id * stats.slamDamagePerStage, origin ?? warning);
        });
        boss.swipeAt = this.time;
        this.bossStrikes++;
        this.bossWarning = undefined;
        this.nextBossStrike = this.time + this.chapter.bossRecovery;
    }

    private nearest(point: Point, range = Infinity, excluded?: Set<Enemy>): Enemy | undefined {
        let target: Enemy | undefined;
        for (const enemy of this.enemies) {
            if (enemy.hp <= 0 || excluded?.has(enemy)) continue;
            const gap = distance(point, enemy);
            if (gap < range) {
                range = gap;
                target = enemy;
            }
        }
        return target;
    }

    private ready(id: SkillId, interval: number, hasTarget: boolean): number {
        const rank = this.rank(id);
        if (!rank || !hasTarget || (this.active.cooldowns[id] ?? 0) > this.time) return 0;
        this.active.cooldowns[id] = this.time + interval;
        return rank;
    }

    private piercingTarget(player: Ranger, nearest: Enemy, range: number, hitLimit: number): Enemy {
        const targets = this.enemies.filter(enemy => enemy.hp > 0 && distance(player, enemy) <= range + enemy.radius + 3);
        let best = nearest;
        let bestHits = 0;
        let bestGap = Infinity;
        for (const target of targets) {
            const gap = distance(player, target);
            const angle = Math.atan2(target.y - player.y, target.x - player.x);
            const end = { x: player.x + Math.cos(angle) * range, y: player.y + Math.sin(angle) * range };
            let hits = 0;
            for (const enemy of targets) {
                if (segmentGap(enemy, player, end) <= enemy.radius + 3 && ++hits === hitLimit) break;
            }
            if (hits > bestHits || (hits === bestHits && gap < bestGap)) {
                best = target;
                bestHits = hits;
                bestGap = gap;
            }
        }
        return best;
    }

    private attack(dt: number, alive: boolean, moving: boolean): void {
        const player = this.player;
        const weapon = this.weaponAttack;
        const count = weapon?.projectileCount || 1;
        const hitLimit = weapon?.hitLimit || 1;
        const scatter = count > 1;
        const piercing = hitLimit > 1;
        const scatterRange = weapon?.range || 150;
        const nearest = alive ? this.nearest(player) : undefined;
        this.active.fireTimer -= dt;
        const canFire = nearest && !moving && this.active.fireTimer <= 0 &&
            (!scatter || distance(player, nearest) <= scatterRange);
        const speed = this.param('shot', 'projectileSpeed');
        const baseLifetime = seconds(this.param('shot', 'lifetimeMs'));
        const target = canFire && piercing ? this.piercingTarget(player, nearest, speed * baseLifetime, hitLimit) : nearest;
        if (!piercing || moving || this.active.fireTimer <= 0) {
            if (target) {
                const angle = Math.atan2(target.y - player.y, target.x - player.x);
                player.aimX = Math.cos(angle);
                player.aimY = Math.sin(angle);
            } else if (Math.hypot(player.moveX, player.moveY) > 0.01) {
                const angle = Math.atan2(player.moveY, player.moveX);
                player.aimX = Math.cos(angle);
                player.aimY = Math.sin(angle);
            }
        }
        if (Math.abs(player.aimX) > 0.24) player.facing = Math.sign(player.aimX);
        if (canFire) {
            const weaponInterval = weapon?.intervalBps || (piercing ? 12000 : weapon && !scatter ? 8500 : bps);
            this.active.fireTimer = seconds(Math.max(1, this.stat(Attr.fireIntervalMs) * this.active.fireRateScale * weaponInterval / bps));
            player.shotAt = this.time;
            const angle = Math.atan2(player.aimY, player.aimX);
            const split = this.rank('split');
            const spread = this.param('split', 'angleMilli') / 1000;
            const damage = Math.max(1, Math.round(this.skillDamage('shot') * (weapon?.damageBps || bps) / bps));
            const fire = (offset: number, damage: number, side: boolean, hitLimit = 1, pellet = false) => {
                this.active.bullets.push({
                    x: player.x, y: player.y,
                    dx: Math.cos(angle + offset) * speed, dy: Math.sin(angle + offset) * speed,
                    damage, remaining: pellet ? Math.min(baseLifetime, scatterRange / speed) : baseLifetime,
                    side, scatter: pellet, hitLimit,
                    hits: hitLimit > 1 ? new Set() : undefined,
                });
            };
            for (let i = 0; i < count; i++) {
                fire((i - (count - 1) / 2) * (weapon?.spreadMilli ?? 0) / 1000, damage, false, hitLimit, scatter);
            }
            if (split) {
                fire(-spread, this.skillDamage('split'), true);
                fire(spread, this.skillDamage('split'), true);
            }
            this.emit('shot', player, 0.14, { end: { x: player.x + Math.cos(angle) * 25, y: player.y + Math.sin(angle) * 25 } });
        }
        this.active.bullets = this.active.bullets.filter((bullet) => {
            const from = bullet.hits ? { x: bullet.x, y: bullet.y } : undefined;
            const travel = Math.min(dt, bullet.remaining);
            bullet.x += bullet.dx * travel;
            bullet.y += bullet.dy * travel;
            bullet.remaining -= dt;
            if (from && bullet.hits) {
                const hits = bullet.hits;
                const targets = this.enemies.filter(enemy => enemy.hp > 0 && !hits.has(enemy) &&
                    segmentGap(enemy, from, bullet) <= enemy.radius + 3);
                const projection = (enemy: Enemy) => (enemy.x - from.x) * bullet.dx + (enemy.y - from.y) * bullet.dy;
                targets.sort((a, b) => projection(a) - projection(b));
                for (const target of targets) {
                    hits.add(target);
                    this.hit(target, bullet.damage, 'shot');
                    if (hits.size >= bullet.hitLimit!) return false;
                }
            } else {
                const target = this.enemies.find(enemy => enemy.hp > 0 && distance(bullet, enemy) <= enemy.radius + 3);
                if (target) {
                    this.hit(target, bullet.damage, bullet.side ? 'split' : 'shot');
                    return false;
                }
            }
            return bullet.remaining > 0 &&
                Math.abs(bullet.x) < arenaWidth / 2 + 16 && Math.abs(bullet.y) < arenaHeight / 2 + 16;
        });

        if (alive) this.castSkills(player);
        this.advanceMeteors();
        this.advanceFireZone();
        this.advanceReturningBlade(dt);
    }

    private castChain(player: Ranger): void {
        const chainTarget = this.rank('chain') ? this.nearest(player, this.param('chain', 'range')) : undefined;
        const chain = this.ready('chain', seconds(this.param('chain', 'cooldownMs')), !!chainTarget);
        if (!chain || !chainTarget) return;
        const evolved = this.isEvolved('chain');
        const limit = chain + this.param('chain', 'extraCount') + (evolved ? 3 : 0);
        const jumpRange = this.param('chain', 'jumpRange') + (evolved ? 20 : 0);
        const damage = this.skillDamage('chain', chain);
        const minDamage = this.param('chain', 'minDamage');
        const falloff = this.param('chain', 'falloff');
        const jumps: { from: Point; target: Enemy; depth: number }[] = [{ from: player, target: chainTarget, depth: 0 }];
        const visited = new Set([chainTarget]);
        for (const { from, target, depth } of jumps) {
            this.emit('chain', from, evolved ? 0.43 : 0.26, { end: { x: target.x, y: target.y } });
            this.hit(target, Math.max(minDamage, damage - falloff * depth), 'chain');
            for (let branch = 0; branch < (evolved ? 2 : 1) && jumps.length < limit; branch++) {
                const next = this.nearest(target, jumpRange, visited);
                if (!next) break;
                visited.add(next);
                jumps.push({ from: target, target: next, depth: depth + 1 });
            }
        }
    }

    private castSkills(player: Ranger): void {
        this.castChain(player);
        const radius = this.param('aura', 'radius') + this.param('aura', 'radiusPerRank') * this.rank('aura');
        const inPulse = (enemy: Enemy) => enemy.hp > 0 && distance(enemy, player) <= radius + enemy.radius;
        const aura = this.ready('aura', seconds(this.param('aura', 'cooldownMs')), this.rank('aura') > 0 && this.enemies.some(inPulse));
        if (aura) {
            this.emit('aura', player, 0.36, { radius });
            for (const enemy of this.enemies) {
                if (inPulse(enemy)) this.hit(enemy, this.skillDamage('aura', aura), 'aura');
            }
        }
        const frostTarget = this.rank('frost') ? this.nearest(player, this.param('frost', 'range')) : undefined;
        const frost = this.ready('frost', seconds(this.param('frost', 'cooldownMs')), !!frostTarget);
        if (frost && frostTarget) {
            const radius = this.param('frost', 'radius') + this.param('frost', 'radiusPerRank') * frost;
            this.emit('frost', frostTarget, 0.6, { radius });
            for (const enemy of this.enemies) {
                if (distance(enemy, frostTarget) > radius + enemy.radius) continue;
                this.hit(enemy, this.skillDamage('frost', frost), 'frost');
                enemy.frozenUntil = this.time + seconds(this.param('frost', 'durationMs') + this.param('frost', 'durationPerRankMs') * frost);
            }
        }
        const blades = this.blades;
        for (const enemy of this.enemies) {
            if (enemy.hp <= 0 || (this.active.orbitHits.get(enemy) ?? 0) > this.time) continue;
            const blade = blades.find(point => distance(point, enemy) < enemy.radius + this.param('orbit', 'hitRadius'));
            if (!blade) continue;
            this.active.orbitHits.set(enemy, this.time + seconds(this.param('orbit', 'cooldownMs')));
            this.hit(enemy, this.skillDamage('orbit'), 'orbit');
            this.emit('orbit', blade, 0.25, { radius: 23 });
        }
        const meteorTarget = this.rank('meteor') ? this.nearest(player) : undefined;
        const meteor = this.ready('meteor', seconds(this.param('meteor', 'cooldownMs')), !!meteorTarget);
        if (meteor && meteorTarget) this.active.meteors.push({
            x: meteorTarget.x, y: meteorTarget.y, radius: this.param('meteor', 'radius') + this.param('meteor', 'radiusPerRank') * meteor,
            start: this.time, end: this.time + seconds(this.param('meteor', 'delayMs')), damage: this.skillDamage('meteor', meteor),
        });
        this.castAdvancedWeapons(player);
    }

    private castAdvancedWeapons(player: Ranger): void {
        for (const id of ['rail', 'fire', 'returnBlade'] as const) {
            if (!this.rank(id) || (this.active.cooldowns[id] ?? 0) > this.time) continue;
            if ((id === 'returnBlade' && this.active.returnBlade) || (id === 'fire' && this.active.fireZone)) continue;
            const p = (key: string) => this.param(id, key);
            const target = this.nearest(player, p('range'));
            const rank = this.ready(id, seconds(p('cooldownMs')), !!target);
            if (!rank || !target) continue;
            const radius = p('radius') + p('radiusPerRank') * rank;
            const damage = this.skillDamage(id, rank);
            if (id === 'fire') {
                const evolved = this.isEvolved('fire');
                this.active.fireZone = {
                    x: target.x, y: target.y, radius: radius + (evolved ? 26 : 0), damage, start: this.time,
                    end: this.time + seconds(p('durationMs') + (evolved ? 600 : 0)),
                    nextTick: this.time, tick: seconds(p('tickMs')) * (evolved ? 0.5 : 1),
                };
                continue;
            }
            const angle = Math.atan2(target.y - player.y, target.x - player.x);
            const destination = {
                x: player.x + Math.cos(angle) * p('range'), y: player.y + Math.sin(angle) * p('range'),
            };
            if (id === 'returnBlade') {
                this.active.returnBlade = {
                    x: player.x, y: player.y, previous: { x: player.x, y: player.y },
                    destination, radius, damage, speed: p('projectileSpeed'), returning: false, hits: new Set(),
                };
                continue;
            }
            for (const enemy of this.enemies) {
                if (segmentGap(enemy, player, destination) <= radius + enemy.radius) this.hit(enemy, damage, 'rail');
            }
            this.emit('rail', player, 0.48, { end: destination, radius });
        }
    }

    private advanceFireZone(): void {
        const zone = this.active.fireZone;
        if (!zone) return;
        let pulsed = false;
        while (this.time + 1e-6 >= zone.nextTick && zone.nextTick < zone.end - 1e-6) {
            for (const enemy of this.enemies) {
                if (distance(enemy, zone) <= zone.radius + enemy.radius) this.hit(enemy, zone.damage, 'fire');
            }
            zone.nextTick += zone.tick;
            pulsed = true;
        }
        if (pulsed) this.emit('fire', zone, 0.34, { radius: zone.radius });
        if (this.time >= zone.end) this.active.fireZone = undefined;
    }

    private advanceReturningBlade(dt: number): void {
        const blade = this.active.returnBlade;
        if (!blade) return;
        const target = blade.returning ? this.player : blade.destination;
        const gap = distance(blade, target);
        blade.previous = { x: blade.x, y: blade.y };
        const travel = blade.speed * dt;
        moveToward(blade, target, travel, gap);
        for (const enemy of this.enemies) {
            if (enemy.hp <= 0 || blade.hits.has(enemy) || segmentGap(enemy, blade.previous, blade) > blade.radius + enemy.radius) continue;
            blade.hits.add(enemy);
            this.hit(enemy, blade.damage, 'returnBlade');
        }
        if (gap > travel) return;
        if (blade.returning) this.active.returnBlade = undefined;
        else {
            blade.returning = true;
            blade.hits.clear();
        }
    }

    private advanceMeteors(): void {
        this.active.meteors = this.active.meteors.filter(mark => {
            if (this.time < mark.end) return true;
            this.emit('meteor', mark, 0.76, { radius: mark.radius });
            for (const enemy of this.enemies) {
                if (distance(enemy, mark) <= mark.radius + enemy.radius) this.hit(enemy, mark.damage, 'meteor');
            }
            return false;
        });
    }
}
