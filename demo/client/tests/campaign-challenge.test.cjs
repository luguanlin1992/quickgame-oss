const { test } = require('node:test');
const assert = require('node:assert/strict');
const { chapterFromStage } = require('../temp/wire-test/campaign-battle.js');
const { challengeBattle } = require('../temp/wire-test/campaign-challenge.js');
const setup = require('./fixtures/campaign-battle.json');

test('高难挑战加密怪潮并增强怪物，沿用原章节时间与编号', () => {
    const stage = chapterFromStage({
        id: 1, name: '废弃街区', mapType: 'solo', durationMs: 45000, bossMonsterId: 4,
        bossFirstWarningMs: 1100, bossWarningMs: 850, bossRecoveryMs: 3600,
        waves: [{ atMs: 0, intervalMs: 950, amount: 1, monsterId: 1 }],
    });
    const challenge = challengeBattle(stage, setup);
    assert.equal(challenge.chapter.id, stage.id);
    assert.equal(challenge.chapter.duration, stage.duration);
    assert.equal(challenge.chapter.challenge, true);
    assert.equal(challenge.chapter.waves[0].amount, 2);
    assert.ok(challenge.chapter.bossRecovery < stage.bossRecovery);
    assert.equal(stage.waves[0].amount, 1);
    assert.equal(challenge.setup.monsters.find(monster => monster.id === 4).health, 325);
    assert.equal(setup.monsters.find(monster => monster.id === 4).health, 250);

    const tuned = challengeBattle(stage, {
        ...setup,
        progression: { ...setup.progression, modifiers: {
            challengeBossHealthBps: 12000, challengeDamageBps: 10000, challengeWaveExtra: 0,
        } },
    });
    assert.equal(tuned.setup.monsters.find(monster => monster.id === 4).health, 300);
    assert.equal(tuned.setup.monsters.find(monster => monster.id === 1).damage, 9);
    assert.equal(tuned.chapter.waves[0].amount, 1);
});
