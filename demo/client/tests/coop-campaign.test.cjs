const test = require('node:test');
const assert = require('node:assert/strict');
const { CoopCampaign } = require('../temp/wire-test/coop-campaign.js');
const setup = require('./fixtures/campaign-battle.json');
const chapter = { id: 4, mapType: 'coop', name: '合作测试', duration: 2, waves: [{ at: 0, interval: 0.6, amount: 1, monsterId: 1 }],
    bossMonsterId: 4, bossFirstWarning: 0.5, bossWarning: 0.5, bossRecovery: 2 };

test('双人合作时按各自的移动输入判定是否普攻', () => {
    const coop = new CoopCampaign(chapter, setup, 71);
    const [first, second] = coop.battle.players;
    coop.step([2, 0]);
    assert.ok(first.x > -35);
    assert.equal(first.shotAt, -Infinity);
    assert.ok(Number.isFinite(second.shotAt));
    coop.step([0, 1]);
    assert.ok(Number.isFinite(first.shotAt));
});

test('the same ordered input frames produce a shared battlefield and two independent heroes', () => {
    const a = new CoopCampaign(chapter, setup, 71);
    const b = new CoopCampaign(chapter, setup, 71);
    a.step([2, 1]);
    b.step([2, 1]);
    assert.ok(a.battle.enemies.length > 0);
    for (let i = 0; i < 24; i++) {
        const inputs = i < 8 ? [2, 1] : [0, 0];
        a.step(inputs);
        b.step(inputs);
    }
    const actors = a.battle.players;
    assert.ok(actors[0].x > actors[1].x);
    assert.ok(a.battle.kills > 0);
    assert.deepEqual(a.battle.players, b.battle.players);
    assert.deepEqual(a.battle.enemies, b.battle.enemies);
    actors[0].hp = 0;
    a.step([0, 0]);
    assert.equal(a.battle.phase, 'playing');
    actors[1].hp = 0;
    a.step([0, 0]);
    assert.equal(a.battle.phase, 'lost');
});

test('both players choose their own upgrade through broadcast input', () => {
    const coop = new CoopCampaign(chapter, setup, 1);
    const battle = coop.battle;
    for (const slot of [0, 1]) battle.asPlayer(slot, () => { battle.xp = battle.nextXP * 3; });
    coop.step([0, 0]);
    assert.equal(battle.phase, 'upgrade');
    assert.equal(battle.level, 2);
    const first = battle.asPlayer(0, () => [battle.choices[0].id, coop.upgradeInput(0, 0)]);
    const second = battle.asPlayer(1, () => [battle.choices[0].id, coop.upgradeInput(1, 0)]);
    const time = battle.time;
    coop.step([first[1], 0]);
    assert.equal(battle.phase, 'upgrade');
    assert.equal(battle.time, time);
    coop.step([first[1], second[1]]);
    assert.equal(battle.asPlayer(0, () => battle.rank(first[0])), 1);
    assert.equal(battle.asPlayer(1, () => battle.rank(second[0])), 1);
    assert.equal(battle.phase, 'playing');
    for (const slot of [0, 1]) battle.asPlayer(slot, () => {
        assert.equal(battle.level, 3);
        assert.equal(battle.xp, 2);
        assert.equal(battle.player.maxHP, 106);
        battle.xp += 6;
    });
    coop.step([0, 0]);
    assert.equal(battle.phase, 'upgrade');
    for (const slot of [0, 1]) battle.asPlayer(slot, () => {
        assert.equal(battle.level, 4);
        assert.equal(battle.xp, 0);
        assert.ok(battle.choices.length > 0);
    });
});

test('合作选技能间隔由开战配置决定，首次仍在 2 级', () => {
    const coop = new CoopCampaign(chapter, {
        ...setup, progression: { ...setup.progression, coopSkillChoiceInterval: 3 },
    }, 1);
    const battle = coop.battle;
    for (const slot of [0, 1]) battle.asPlayer(slot, () => { battle.xp = 18; });
    coop.step([0, 0]);
    assert.equal(battle.phase, 'upgrade');
    assert.equal(battle.level, 2);
    coop.step([coop.upgradeInput(0, 0), coop.upgradeInput(1, 0)]);
    assert.equal(battle.phase, 'playing');
    assert.equal(battle.level, 4);
    assert.equal(battle.xp, 0);
    for (const slot of [0, 1]) battle.asPlayer(slot, () => { battle.xp = 10; });
    coop.step([0, 0]);
    assert.equal(battle.phase, 'upgrade');
    assert.equal(battle.level, 5);
});

test('players can clear a shared boss and the result stops advancing', () => {
    const monsters = setup.monsters.map(monster => monster.id === chapter.bossMonsterId ? { ...monster, health: 15 } : monster);
    const coop = new CoopCampaign({ ...chapter, duration: 0.3 }, { ...setup, monsters }, 40);
    const battle = coop.battle;
    for (let i = 0; i < 300 && battle.phase !== 'won'; i++) {
        if (battle.phase === 'upgrade') coop.step([coop.upgradeInput(0, 0), coop.upgradeInput(1, 0)]);
        else coop.step([0, 0]);
    }
    assert.equal(battle.phase, 'won');
    assert.ok(battle.effects.some(effect => effect.kind === 'kill' && effect.enemyKind === 'boss'));
    const wonAt = battle.time;
    coop.step([2, 1]);
    assert.equal(battle.time, wonAt);
});
