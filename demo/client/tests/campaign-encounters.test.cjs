const { test } = require('node:test');
const assert = require('node:assert/strict');
const { Battle, chapterFromStage } = require('../temp/wire-test/campaign-battle.js');
const setup = require('./fixtures/campaign-battle.json');
const stages = require('../../config/json/CampaignStage.json');
const monsters = Object.values(require('../../config/json/BattleMonster.json'));

function encounter(stageId, modifiers) {
    return new Battle(chapterFromStage(stages[stageId]), {
        ...setup, monsters,
        progression: { ...setup.progression, modifiers },
        initialAttributes: { ...setup.initialAttributes, 2: 0 },
    }, () => 0.5);
}

function advanceTo(battle, time) {
    battle.time = time;
    battle.step(0.01, 0, 0);
}

test('废弃街区后半程在远程怪批次中混入近战压力', () => {
    const battle = encounter(1);
    advanceTo(battle, 25);
    advanceTo(battle, 26.5);
    const wave = battle.enemies.filter(enemy => enemy.born === battle.time);
    assert.ok(wave.some(enemy => enemy.kind === 'spitter'));
    assert.ok(wave.some(enemy => enemy.kind === 'walker'));
});

test('中场精英只出现一次，击杀后宝箱可在无进化资格时兑换经验', () => {
    const battle = encounter(1);
    advanceTo(battle, 30);
    const elite = battle.enemies.find(enemy => enemy.elite);
    assert.ok(elite);
    assert.ok(elite.maxHP > monsters.find(monster => monster.id === elite.monsterId).health);
    assert.equal(battle.phase, 'playing');
    elite.hp = 0;
    elite.x = 70;
    elite.y = 0;
    advanceTo(battle, 30.2);
    assert.ok(battle.pickups.some(pickup => pickup.kind === 'chest'));
    assert.equal(battle.xp, 0);
    battle.player.x = 70;
    advanceTo(battle, 30.8);
    assert.ok(battle.level > 1);
    assert.ok(!battle.pickups.some(pickup => pickup.kind === 'chest'));
    assert.ok(!battle.enemies.some(enemy => enemy.elite));
});

test('精英在身边倒下后可先走开，配齐武器和配件再回来开箱', () => {
    const battle = encounter(1);
    advanceTo(battle, 31);
    const elite = battle.enemies.find(enemy => enemy.elite);
    Object.assign(elite, { x: 0, y: 0, hp: 0 });
    advanceTo(battle, 31.1);
    advanceTo(battle, 31.2);
    assert.ok(battle.pickups.some(pickup => pickup.kind === 'chest'));
    battle.player.x = 70;
    advanceTo(battle, 33);
    assert.ok(battle.pickups.some(pickup => pickup.kind === 'chest'));
    battle.ranks.chain = 4;
    battle.ranks.rate = 1;
    battle.player.x = 0;
    advanceTo(battle, 33.1);
    assert.ok(battle.isEvolved('chain'));
    assert.ok(!battle.pickups.some(pickup => pickup.kind === 'chest'));
});

test('磁铁在玩家靠近时回收战场远端的经验晶体', () => {
    const battle = encounter(1);
    advanceTo(battle, 13);
    const magnet = battle.pickups?.find(pickup => pickup.kind === 'magnet');
    assert.ok(magnet);
    battle.crystals.push({ x: 175, y: 220, xp: 2 }, { x: -175, y: -220, xp: 1 });
    advanceTo(battle, 13.2);
    assert.equal(battle.crystals.length, 2);
    Object.assign(battle.player, { x: magnet.x, y: magnet.y });
    advanceTo(battle, 13.4);
    assert.equal(battle.crystals.length, 0);
    assert.equal(battle.xp, 3);
});

test('战术炸弹伤害周围的怪物，急救包将生命恢复到上限', () => {
    const battle = encounter(1, { bombDamage: 37 });
    advanceTo(battle, 24.5);
    const heal = battle.pickups?.find(pickup => pickup.kind === 'heal');
    assert.ok(heal);
    battle.player.hp = battle.player.maxHP - 3;
    Object.assign(battle.player, { x: heal.x, y: heal.y });
    advanceTo(battle, 24.7);
    assert.equal(battle.player.hp, battle.player.maxHP);
    advanceTo(battle, 37);
    const bomb = battle.pickups.find(pickup => pickup.kind === 'bomb');
    assert.ok(bomb);
    const enemy = { x: bomb.x + 28, y: bomb.y, monsterId: 3, kind: 'brute', hp: 150, maxHP: 150, radius: 15 };
    battle.enemies.push(enemy);
    Object.assign(battle.player, { x: bomb.x, y: bomb.y });
    advanceTo(battle, 37.2);
    assert.equal(enemy.hp, 113);
    assert.ok(!battle.pickups.some(pickup => pickup.kind === 'bomb'));
});

test('封锁车站首领预警是一条锁定路线，横移可以躲开', () => {
    for (const dodge of [false, true]) {
        const battle = encounter(2);
        advanceTo(battle, 60);
        advanceTo(battle, 61.2);
        const warning = battle.bossWarning;
        assert.ok(warning?.origin);
        const hp = battle.player.hp;
        if (dodge) battle.player.x = 75;
        advanceTo(battle, warning.end);
        assert.equal(battle.player.hp < hp, !dodge);
        assert.equal(battle.bossWarning, undefined);
    }
});

for (let id = 4; id <= 10; id++) {
    test(`主线 ${id} 的专属精英和首领按三分钟节奏登场`, () => {
        assert.equal(stages[id]?.mapType, 'solo');
        const battle = encounter(id);
        assert.equal(battle.chapter.duration, 165);
        advanceTo(battle, 0);
        assert.ok(battle.enemies.some(enemy => enemy.monsterId >= 11), '首段应有新怪');
        advanceTo(battle, 115);
        assert.ok(battle.enemies.some(enemy => enemy.elite && enemy.monsterId >= 11), '中段应有新精英');
        assert.ok(battle.pickups.some(pickup => pickup.kind === 'heal'));
        advanceTo(battle, 164.9);
        assert.ok(!battle.enemies.some(enemy => enemy.kind === 'boss'));
        advanceTo(battle, 165);
        const boss = battle.enemies.find(enemy => enemy.kind === 'boss');
        assert.equal(boss?.monsterId, 24 + id - 4);
        boss.hp = 0;
        advanceTo(battle, 165.1);
        assert.equal(battle.phase, 'won');
    });
}
