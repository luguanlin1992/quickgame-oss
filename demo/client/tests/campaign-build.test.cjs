const { test } = require('node:test');
const assert = require('node:assert/strict');
const { Battle, chapterFromStage } = require('../temp/wire-test/campaign-battle.js');
const setup = {
    ...require('./fixtures/campaign-battle.json'),
    skills: Object.values(require('../../config/json/BattleSkill.json')).map(skill => ({ attributes: {}, ...skill })),
};

const chapter = chapterFromStage({
    id: 1, name: '构筑测试', durationMs: 100000, bossMonsterId: 4,
    bossFirstWarningMs: 1000, bossWarningMs: 1000, bossRecoveryMs: 1000,
    waves: [{ atMs: 0, intervalMs: 100000, amount: 0, monsterId: 1 }],
});
const makeBattle = (options = {}, partySize = 1) => new Battle(chapter, { ...setup, ...options }, () => 0, partySize);
const enemy = (x, y = 0) => ({ x, y, monsterId: 3, kind: 'brute', hp: 200, maxHP: 200, radius: 15 });
const tick = battle => battle.step(1 / 60, 0, 0);

test('技能栏满后仍可强化已装配技能，升级可同时选择主动和被动技能', () => {
    const battle = makeBattle();
    Object.assign(battle.ranks, { chain: 1, frost: 1, shield: 1, power: 1, rate: 1, speed: 1 });
    battle.xp = battle.nextXP;
    tick(battle);

    assert.equal(battle.choices.length, 3);
    assert.ok(battle.choices.some(choice => choice.category === 'passive'));
    assert.ok(battle.choices.some(choice => choice.category === 'weapon'));
    assert.ok(battle.choices.every(choice => battle.rank(choice.id) === 1));
    battle.choose('orbit');
    assert.equal(battle.phase, 'upgrade');
    battle.choose('chain');
    assert.equal(battle.rank('chain'), 2);
    assert.deepEqual(battle.buildSlots, { weapons: 3, weaponLimit: 3, passives: 3, passiveLimit: 3 });
});

test('武器升满后，升级卡仍会给出可用于进化的被动配件', () => {
    const battle = makeBattle();
    battle.ranks.fire = 4;
    battle.xp = battle.nextXP;
    tick(battle);
    assert.ok(battle.choices.some(choice => choice.id === 'power'));
    assert.ok(battle.choices.some(choice => choice.category !== 'passive'));
});

test('单人第一张升级卡给出进化武器路线，后续可专注完成配方', () => {
    const stage = require('../../config/json/CampaignStage.json')[1];
    const monsters = Object.values(require('../../config/json/BattleMonster.json'));
    const battle = new Battle(chapterFromStage(stage), { ...setup, monsters }, () => 0.22);
    const levelUp = () => {
        battle.xp += battle.nextXP;
        tick(battle);
    };
    levelUp();
    const weapon = battle.choices.find(choice => choice.id === 'chain' || choice.id === 'fire');
    assert.ok(weapon);
    assert.equal(battle.choices.length, 3);
    assert.ok(battle.choices.some(choice => choice.category === 'passive'));
    battle.choose(weapon.id);
    const { passiveId } = battle.evolutionFor(weapon.id);
    levelUp();
    battle.choose(passiveId);
    for (let i = 0; i < 3; i++) {
        levelUp();
        battle.choose(weapon.id);
    }
    assert.equal(battle.tryEvolveFromElite()?.weaponId, weapon.id);
});

test('宝箱要求满阶武器及配件，联机优先为拾取者进化且每箱只进化一把', () => {
    const battle = makeBattle({}, 2);
    battle.asPlayer(0, () => Object.assign(battle.ranks, { chain: 3, rate: 1, fire: 4 }));
    battle.asPlayer(1, () => Object.assign(battle.ranks, { chain: 4 }));
    assert.equal(battle.tryEvolveFromElite?.(), undefined);
    battle.asPlayer(0, () => { battle.ranks.chain = 4; });
    battle.asPlayer(1, () => { battle.ranks.rate = 1; });

    const first = battle.asPlayer(1, () => battle.tryEvolveFromElite?.());
    assert.equal(first?.weaponId, 'chain');
    assert.equal(battle.asPlayer(1, () => battle.isEvolved('chain')), true);
    assert.equal(battle.isEvolved('chain'), false);
    assert.equal(battle.rank('chain'), 4);
    const second = battle.asPlayer(1, () => battle.tryEvolveFromElite());
    assert.equal(second?.weaponId, 'chain');
    assert.equal(battle.isEvolved('chain'), true);
    assert.equal(battle.tryEvolveFromElite(), undefined);
    assert.equal(battle.effects.filter(effect => effect.kind === 'evolution').length, 2);
});

test('雷暴矩阵从命中点向两侧分岔，单次施放不会重复击中同一个敌人', () => {
    const run = evolved => {
        const battle = makeBattle();
        Object.assign(battle.ranks, { chain: 4, rate: 1 });
        if (evolved) battle.tryEvolveFromElite?.();
        battle.enemies.push(enemy(90), enemy(90, 65), enemy(90, -65), enemy(90, 125), enemy(90, -125));
        tick(battle);
        return battle.damageEvents.filter(effect => effect.source === 'chain').map(effect => effect.y);
    };
    assert.deepEqual(run(false), [0, 65, 125]);
    assert.deepEqual(run(true), [0, 65, -65, 125, -125]);
});

test('炼狱火海烧及原火区之外并更频繁地造成伤害', () => {
    const run = evolved => {
        const battle = makeBattle();
        Object.assign(battle.ranks, { fire: 4, power: 1 });
        if (evolved) battle.tryEvolveFromElite?.();
        const edge = enemy(105, 76);
        battle.enemies.push(enemy(105), edge);
        for (let i = 0; i < 16; i++) tick(battle);
        return { edgeHP: edge.hp, fireHits: battle.damageEvents.filter(effect => effect.source === 'fire').length };
    };
    const base = run(false);
    const evolved = run(true);
    assert.equal(base.edgeHP, 200);
    assert.ok(evolved.edgeHP < 200);
    assert.ok(evolved.fireHits >= base.fireHits + 2);
});

const scatter = { projectileCount: 3, spreadMilli: 240, hitLimit: 1, damageBps: 5500 };
const pierce = { projectileCount: 1, hitLimit: 2, damageBps: 10000 };
const single = { projectileCount: 1, hitLimit: 1, damageBps: 10000 };

test('霰火只在近程停步后发射，远处目标不会消耗开火机会', () => {
    const battle = makeBattle({ weaponAttack: scatter });
    const target = enemy(180);
    battle.enemies.push(target);
    tick(battle);
    assert.equal(battle.bullets.length, 0);
    target.x = 120;
    battle.step(1 / 60, 0, 1);
    assert.equal(battle.bullets.length, 0);
    tick(battle);
    assert.equal(battle.bullets.length, 3);
});

test('单发主武器保持近敌优先，穿透主武器优先命中成列目标', () => {
    const run = weaponAttack => {
        const battle = makeBattle({ weaponAttack });
        const targets = [enemy(-60), enemy(88), enemy(148)];
        battle.enemies.push(...targets);
        tick(battle);
        const aim = battle.player.aimX;
        for (let i = 0; i < 16; i++) {
            tick(battle);
            assert.equal(battle.player.aimX, aim);
        }
        return targets.map(target => target.hp < 200);
    };
    assert.deepEqual(run(single), [true, false, false]);
    assert.deepEqual(run(pierce), [false, true, true]);
});

test('单发主武器对单体目标的射速快于穿透主武器', () => {
    const shots = weaponAttack => {
        const battle = makeBattle({ weaponAttack });
        battle.enemies.push(enemy(150));
        let count = 0;
        for (let i = 0; i < 30; i++) {
            tick(battle);
            if (battle.player.shotAt === battle.time) count++;
        }
        return count;
    };
    assert.equal(shots(single), 2);
    assert.equal(shots(pierce), 1);
    assert.equal(shots({ ...pierce, intervalBps: 7500 }), 2);
});
