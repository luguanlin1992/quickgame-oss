const { test } = require('node:test');
const assert = require('node:assert/strict');
const { Battle, chapterFromStage } = require('../temp/wire-test/campaign-battle.js');

const setup = require('./fixtures/campaign-battle.json');

const makeBattle = (chapter, random) => new Battle(chapter, setup, random);

const chapter = chapterFromStage({
    id: 1, name: '测试关卡', durationMs: 45000, bossMonsterId: 4,
    bossFirstWarningMs: 1100, bossWarningMs: 850, bossRecoveryMs: 3600,
    waves: [
        { atMs: 0, intervalMs: 950, amount: 1, monsterId: 1 },
        { atMs: 14000, intervalMs: 800, amount: 2, monsterId: 1 },
        { atMs: 30000, intervalMs: 750, amount: 2, monsterId: 2 },
    ],
});

test('服务端下发的配置控制刷怪切段、每批数量和首领预警节奏', () => {
    const battle = makeBattle(chapterFromStage({
        id: 1, name: '节奏测试', durationMs: 1000, bossMonsterId: 4,
        bossFirstWarningMs: 250, bossWarningMs: 125, bossRecoveryMs: 250,
        waves: [
            { atMs: 0, intervalMs: 250, amount: 1, monsterId: 1 },
            { atMs: 500, intervalMs: 375, amount: 2, monsterId: 3 },
        ],
    }), () => 0.5);
    const step = () => battle.step(0.125, 0, 0);
    const born = () => battle.enemies.filter(enemy => enemy.born === battle.time).map(enemy => enemy.kind);
    step();
    assert.deepEqual(born(), ['walker']);
    step();
    assert.deepEqual(born(), []);
    step();
    assert.deepEqual(born(), ['walker']);
    step();
    assert.deepEqual(born(), ['brute', 'brute']);
    while (battle.time < 0.875) step();
    assert.deepEqual(born(), ['brute', 'brute']);
    step();
    assert.deepEqual(born(), ['boss']);
    assert.equal(battle.enemies.find(enemy => enemy.kind === 'boss').maxHP, 250);
    step();
    assert.equal(battle.bossWarning, undefined);
    step();
    assert.equal(battle.bossWarning.end, 1.375);
    step();
    assert.equal(battle.bossWarning, undefined);
    step();
    assert.equal(battle.bossWarning, undefined);
    step();
    assert.equal(battle.bossWarning.start, 1.625);
});

test('移动、怪潮、升级和最终首领形成完整的本地通关流程', () => {
    const battle = makeBattle(chapter, () => 0.5);
    for (let i = 0; i < 30; i++) battle.step(1 / 30, 1, 0);
    assert.ok(battle.player.x > 0);
    assert.ok(battle.enemies.length > 0);

    let upgrades = 0;
    let spawnedBoss = false;
    for (let i = 0; i < 120 * 30 && battle.phase !== 'won' && battle.phase !== 'lost'; i++) {
        if (battle.phase === 'upgrade') {
            const time = battle.time;
            battle.step(1 / 30, 1, 0);
            assert.equal(battle.time, time);
            assert.equal(battle.choices.length, 3);
            battle.choose(battle.choices[0].id);
            upgrades++;
        }
        const boss = battle.enemies.find((enemy) => enemy.kind === 'boss');
        spawnedBoss ||= !!boss;
        assert.notEqual(battle.phase, 'won');
        // 每秒前半段走位拾取晶体，后半段停下射击。
        const angle = i * 0.03;
        const moving = i % 30 < 15;
        battle.step(1 / 30, moving ? Math.cos(angle) : 0, moving ? Math.sin(angle) : 0);
    }
    assert.ok(upgrades > 0);
    assert.ok(spawnedBoss);
    assert.equal(battle.phase, 'won');
});

test('角色倒下后战斗时间和结果保持固定', () => {
    const battle = makeBattle(quiet, () => 0.5);
    battle.player.hp = 10;
    battle.enemies.push(enemy(22));
    for (let i = 0; i < 60 && battle.phase !== 'lost'; i++) battle.step(1 / 60, 0, 0);
    assert.equal(battle.phase, 'lost');
    const time = battle.time;
    battle.step(1 / 30, 1, 0);
    assert.equal(battle.time, time);
});

const quiet = { ...chapter, duration: 100, waves: [{ at: 0, interval: 100, amount: 0, monsterId: 1 }] };
const enemy = (x, y = 0) => ({ x, y, monsterId: 3, kind: 'brute', hp: 200, maxHP: 200, radius: 15 });
function pick(battle, id) {
    battle.xp += battle.nextXP;
    battle.step(1 / 60, 0, 0);
    assert.ok(battle.choices.some(choice => choice.id === id), `缺少技能 ${id}`);
    battle.choose(id);
}

test('随机升级包含不同的选项和至少一种战斗技能，并且暂停战斗', () => {
    for (let i = 0; i < 100; i++) {
        const battle = makeBattle(quiet, () => i / 100);
        battle.xp = battle.nextXP;
        battle.step(1 / 60, 0, 0);
        const time = battle.time;
        battle.step(1, 1, 0);
        assert.equal(battle.time, time);
        assert.equal(new Set(battle.choices.map(choice => choice.id)).size, 3);
        assert.ok(battle.choices.some(choice => choice.category !== 'passive'));
        assert.ok(battle.choices.every(choice => choice.category));
    }
});

test('连锁闪电只跳到近处不同目标，升级后可多跳一个目标', () => {
    const battle = makeBattle(quiet, () => 0);
    pick(battle, 'chain');
    pick(battle, 'chain');
    const targets = [enemy(100), enemy(100, 58), enemy(100, 116), enemy(-160)];
    battle.enemies.push(...targets);
    battle.step(1 / 60, 0, 0);
    assert.ok(targets.slice(0, 3).every(target => target.hp < 200));
    assert.equal(targets[3].hp, 200);
    assert.equal(battle.effects.filter(effect => effect.kind === 'chain').length, 3);
});

test('陨火先显示落点，离开落点的敌人不会受伤', () => {
    const battle = makeBattle(quiet, () => 0.62);
    pick(battle, 'meteor');
    const targets = [enemy(95), enemy(95, 35)];
    battle.enemies.push(...targets);
    battle.step(1 / 60, 0, 0);
    assert.ok(battle.meteors.length > 0);
    assert.ok(targets.every(target => target.hp === 200));
    targets[1].x = -180;
    for (let i = 0; i < 35; i++) battle.step(1 / 60, 0, 0);
    assert.ok(battle.effects.some(effect => effect.kind === 'meteor'));
    assert.equal(targets[1].hp, 200);
});

test('首领预警期间不伤害玩家，离开落点后可以躲开', () => {
    for (const dodge of [false, true]) {
        const monsters = setup.monsters.map(monster => monster.id === quiet.bossMonsterId ? { ...monster, health: 9999 } : monster);
        const battle = new Battle({ ...quiet, duration: 0 }, { ...setup, monsters }, () => 0);
        for (let i = 0; i < 150 && !battle.bossWarning; i++) battle.step(1 / 60, 0, 0);
        assert.ok(battle.bossWarning);
        assert.equal(battle.player.hp, 100);
        while (battle.bossWarning) battle.step(1 / 60, 0, dodge ? 1 : 0);
        assert.equal(battle.player.hp < 100, !dodge);
    }
});

test('满级脉冲会在升级后的伤害边缘触发', () => {
    const battle = makeBattle(quiet, () => 0.5);
    for (let i = 0; i < 4; i++) pick(battle, 'aura');
    const target = { ...enemy(107), monsterId: 1, kind: 'walker', radius: 11 };
    battle.enemies.push(target);
    battle.step(1 / 60, 0, 0);
    assert.ok(target.hp < 200);
});

test('近战怪先蓄力再出手，玩家可以离开攻击范围', () => {
    for (const dodge of [false, true]) {
        const battle = makeBattle(quiet, () => 0);
        const target = enemy(22);
        battle.enemies.push(target);
        battle.step(1 / 60, 0, 0);
        assert.ok(target.strikeAt > battle.time);
        assert.equal(battle.player.hp, 100);
        for (let i = 0; i < 35; i++) battle.step(1 / 60, dodge ? -1 : 0, 0);
        assert.ok(battle.effects.some(effect => effect.kind === 'claw'));
        assert.equal(battle.player.hp < 100, !dodge);
    }
});

test('移动和开火使用各自的姿态，暂停后动作时间保持不动', () => {
    const battle = makeBattle(quiet, () => 0);
    battle.enemies.push(enemy(150));
    battle.step(1 / 60, -1, 0);
    assert.ok(battle.player.walk > 0);
    assert.ok(battle.player.moveX < 0);
    assert.equal(battle.bullets.length, 0);
    assert.ok(!battle.effects.some(effect => effect.kind === 'shot'));
    battle.step(1 / 60, 0, 0);
    assert.ok(battle.player.aimX > 0);
    assert.equal(battle.player.shotAt, battle.time);
    assert.equal(battle.bullets.length, 1);
    battle.xp = battle.nextXP;
    battle.step(1 / 60, -1, 0);
    const pose = { ...battle.player };
    battle.step(1, 1, 0);
    assert.deepEqual(battle.player, pose);
});

test('走位期间已发出的普攻子弹继续飞行，自动技能仍可触发', () => {
    const battle = makeBattle(quiet, () => 0);
    battle.enemies.push(enemy(150));
    battle.step(1 / 60, 0, 0);
    const [bullet] = battle.bullets;
    const { x } = bullet;
    battle.ranks.chain = 1;
    battle.step(1 / 60, 0, 1);
    assert.ok(bullet.x > x);
    assert.ok(battle.effects.some(effect => effect.kind === 'chain'));
});

test('同一波连续击杀触发连杀特效，间隔太久会重新累计', () => {
    const battle = makeBattle(quiet, () => 0);
    const kill = () => {
        battle.enemies.push({ ...enemy(100), hp: 0 });
        battle.step(1 / 60, 0, 0);
    };
    kill();
    kill();
    assert.ok(!battle.effects.some(effect => effect.kind === 'combo'));
    kill();
    assert.equal(battle.combo, 3);
    assert.equal(battle.effects.find(effect => effect.kind === 'combo')?.amount, 3);
    for (let i = 0; i < 170; i++) battle.step(1 / 60, 0, 0);
    assert.equal(battle.combo, 0);
    kill();
    assert.equal(battle.combo, 1);
    assert.equal(battle.kills, 4);
});

test('同一帧的不同技能命中同一目标时分别显示伤害', () => {
    const battle = makeBattle(quiet, () => 0);
    battle.ranks.chain = 1;
    battle.ranks.frost = 1;
    const target = enemy(100);
    battle.enemies.push(target);
    battle.step(1 / 60, 0, 0);
    const hits = battle.effects.filter(effect => effect.kind === 'hit');
    assert.deepEqual(hits.map(effect => effect.amount), [24, 15]);
    assert.equal(target.hp, 161);
});

test('大范围命中不会被共享特效上限挤掉伤害数字', () => {
    const battle = makeBattle(quiet, () => 0);
    battle.ranks.aura = 4;
    battle.enemies.push(...Array.from({ length: 150 }, (_, i) => enemy(70, (i % 20) - 10)));
    battle.step(1 / 60, 0, 0);
    assert.equal(battle.damageEvents?.length, 150);
    assert.ok(battle.damageEvents.every(event => event.amount === 48));
});

test('初始属性和局内升级增量分别来自开战快照', () => {
    const battle = new Battle(quiet, {
        ...setup,
        initialAttributes: { 1: 135, 2: 40, 3: 200, 4: 470, 5: 94, 6: 0 },
        progression: { initialXp: 4, xpPerLevel: 2, attributes: { 1: 7 } },
        skills: setup.skills.filter(skill => skill.code === 'shot'),
    }, () => 0.5);
    assert.equal(battle.player.hp, 135);
    battle.xp = 4;
    battle.step(0.1, 1, 0);
    assert.equal(battle.player.x, 20);
    assert.equal(battle.level, 2);
    assert.equal(battle.player.maxHP, 142);
});

test('技能伤害使用配置里的等级成长和攻击系数', () => {
    const battle = new Battle(quiet, {
        ...setup,
        initialAttributes: { ...setup.initialAttributes, 2: 40 },
        skills: setup.skills.map(skill => skill.code === 'aura'
            ? { ...skill, params: { ...skill.params, damage: 5, damagePerRank: 7, attackBps: 2500 } }
            : skill),
    }, () => 0);
    battle.ranks.aura = 2;
    const target = enemy(65);
    battle.enemies.push(target);
    battle.step(1 / 60, 0, 0);
    assert.equal(target.hp, 171);
    assert.ok(battle.damageEvents.some(event => event.source === 'aura' && event.amount === 29));
});

test('没有可选技能时，批量结算经验并保留未用完的经验', () => {
    const battle = new Battle(quiet, {
        ...setup,
        progression: { initialXp: 4, xpPerLevel: 2, attributes: { 1: 3 } },
        skills: setup.skills.filter(skill => skill.code === 'shot'),
    });
    battle.xp = 2_000_120_008;
    battle.step(1 / 60, 0, 0);
    assert.equal(battle.level, 44_722);
    assert.equal(battle.nextXP, 89_446);
    assert.equal(battle.xp, 18_004);
    assert.equal(battle.player.maxHP, 134_263);
    assert.equal(battle.phase, 'playing');
});

test('两个波次可刷同种怪的不同记录，并按各自配置掉落经验', () => {
    const walker = setup.monsters.find(monster => monster.id === 1);
    const monsters = [...setup.monsters, { ...walker, id: 10, health: 81, speed: 80, xp: 4 }];
    const battle = new Battle(chapterFromStage({
        id: 1, name: '变体测试', durationMs: 4000, bossMonsterId: 4,
        bossFirstWarningMs: 1100, bossWarningMs: 850, bossRecoveryMs: 3600,
        waves: [
            { atMs: 0, intervalMs: 1000, amount: 1, monsterId: 1 },
            { atMs: 500, intervalMs: 1000, amount: 1, monsterId: 10 },
        ],
    }), { ...setup, monsters, progression: { ...setup.progression, initialXp: 10 } }, () => 0.5);
    battle.step(0.25, 0, 0);
    const first = battle.enemies[0];
    battle.step(0.25, 0, 0);
    const second = battle.enemies[1];
    assert.deepEqual([first.kind, second.kind], ['walker', 'walker']);
    assert.deepEqual([first.maxHP, second.maxHP], [23, 81]);
    assert.deepEqual([first.walk, second.walk], [28.5, 20]);
    first.hp = second.hp = 0;
    Object.assign(first, { x: 0, y: 0 });
    Object.assign(second, { x: 0, y: 0 });
    battle.step(0.01, 0, 0);
    assert.equal(battle.xp, 5);
});

test('首领死亡时在战斗结束前结算该记录配置的经验', () => {
    const bossConfig = setup.monsters.find(monster => monster.id === quiet.bossMonsterId);
    const monsters = [...setup.monsters, { ...bossConfig, id: 11, health: 150, xp: 7 }];
    const battle = new Battle({ ...quiet, duration: 0, bossMonsterId: 11 }, { ...setup, monsters }, () => 0.5);
    battle.step(0.01, 0, 0);
    const boss = battle.enemies[0];
    assert.equal(boss.maxHP, 150);
    boss.hp = 0;
    battle.step(0.01, 0, 0);
    assert.equal(battle.phase, 'won');
    assert.equal(battle.xp, 7);
});

const liveSetup = {
    ...setup,
    skills: Object.values(require('../../config/json/BattleSkill.json')).map(skill => ({ attributes: {}, ...skill })),
    monsters: Object.values(require('../../config/json/BattleMonster.json')),
};

test('轨道光束贯穿直线目标，高阶光束能扫中更宽的队列', () => {
    const run = rank => {
        const battle = new Battle(quiet, liveSetup, () => 0);
        battle.ranks.rail = rank;
        const targets = [enemy(65), enemy(140), enemy(170, 42), enemy(155, 100)];
        battle.enemies.push(...targets);
        battle.step(1 / 60, 0, 0);
        assert.ok(battle.effects.some(effect => effect.kind === 'rail'));
        return targets.map(target => target.hp < 200);
    };
    assert.deepEqual(run(1), [true, true, false, false]);
    assert.deepEqual(run(4), [true, true, true, false]);
});

test('燃烧区周期伤害，回旋刃飞行后折返并能再次命中', () => {
    for (const id of ['fire', 'returnBlade']) {
        const battle = new Battle(quiet, liveSetup, () => 0);
        battle.ranks[id] = 1;
        const target = { ...enemy(105), hp: 999, maxHP: 999, readyAt: Infinity };
        battle.enemies.push(target);
        let hits = 0;
        for (let i = 0; i < 70; i++) {
            battle.step(1 / 60, 0, 0);
            hits += battle.damageEvents.filter(e => e.source === id && e.start === battle.time).length;
        }
        assert.ok(hits >= 2, `${id} 应多次命中`);
    }
});

test('冲锋兽锁定冲锋路径，预警后走位可躲避', () => {
    for (const dodge of [false, true]) {
        const battle = new Battle(quiet, liveSetup, () => 0);
        battle.enemies.push({ ...enemy(105), kind: 'charger', monsterId: 9, hp: 999 });
        battle.step(1 / 60, 0, 0);
        assert.ok(battle.enemies[0].strikeAt > battle.time);
        assert.equal(battle.player.hp, 100);
        for (let i = 0; i < 50; i++) battle.step(1 / 60, 0, dodge ? 1 : 0);
        assert.equal(battle.player.hp < 100, !dodge);
    }
});

test('毒囊怪蓄力后发出可见毒弹，飞到玩家身边才造成伤害', () => {
    const battle = new Battle(quiet, liveSetup, () => 0);
    battle.enemies.push({ ...enemy(130), kind: 'spitter', monsterId: 8, hp: 999 });
    battle.step(0.01, 0, 0);
    assert.equal(battle.enemyWarnings[0].kind, 'spitter');
    assert.equal(battle.enemyBullets?.length ?? 0, 0);
    battle.step(0.75, 0, 0);
    assert.equal(battle.player.hp, 100);
    assert.equal(battle.enemyBullets.length, 1);
    battle.step(0.75, 0, 0);
    assert.equal(battle.player.hp, 89);
    assert.equal(battle.enemyBullets.length, 0);
});

test('玩家可以侧移躲开毒弹，脱靶的毒弹会消失', () => {
    const battle = new Battle(quiet, liveSetup, () => 0);
    const spitter = { ...enemy(130), kind: 'spitter', monsterId: 8, hp: 999 };
    battle.enemies.push(spitter);
    battle.step(0.01, 0, 0);
    battle.step(0.75, 0, 1);
    assert.equal(battle.enemyBullets?.length, 1);
    spitter.hp = 0;
    battle.step(0.75, 0, 0);
    assert.ok(battle.enemyBullets[0].x < 0);
    assert.equal(battle.player.hp, 100);
    battle.step(0.5, 0, 0);
    assert.equal(battle.enemyBullets.length, 0);
});

test('双人战斗中一枚毒弹只击中飞行路线上最先碰到的玩家', () => {
    const battle = new Battle(quiet, liveSetup, () => 0, 2);
    battle.enemies.push({ ...enemy(130), kind: 'spitter', monsterId: 8, hp: 999 });
    battle.step(0.01, 0, 0);
    battle.step(0.75, 0, 0);
    assert.deepEqual(battle.players.map(player => player.hp), [100, 100]);
    battle.step(0.9, 0, 0);
    assert.deepEqual(battle.players.map(player => player.hp), [100, 89]);
});

test('裂殖体死亡后仅分裂一次', () => {
    const battle = new Battle(quiet, liveSetup, () => 0);
    battle.enemies.push({ ...enemy(80), kind: 'splitter', monsterId: 10, hp: 0 });
    battle.step(1 / 60, 0, 0);
    assert.deepEqual(battle.enemies.map(e => e.kind), ['runner', 'runner']);
    battle.enemies.forEach(e => { e.hp = 0; });
    battle.step(1 / 60, 0, 0);
    assert.equal(battle.enemies.length, 0);
    assert.equal(battle.kills, 3);
});

test('满屏火区伤害不会挤掉同一帧的轨道光束', () => {
    const battle = new Battle(quiet, liveSetup, () => 0);
    battle.ranks.rail = 4;
    battle.ranks.fire = 4;
    battle.enemies.push(...Array.from({ length: 150 }, (_, i) => enemy(105, i % 11 - 5)));
    battle.step(1 / 60, 0, 0);
    assert.equal(battle.damageEvents.length, 300);
    assert.ok(battle.effects.some(effect => effect.kind === 'rail'));
    assert.ok(battle.effects.some(effect => effect.kind === 'fire'));
});

test('三种新武器均可通过正常升级选项习得并继续强化', () => {
    const active = liveSetup.skills.filter(skill => skill.category === 'weapon' || skill.category === 'defense');
    for (const id of ['rail', 'fire', 'returnBlade']) {
        const roll = (active.findIndex(skill => skill.code === id) + 0.5) / active.length;
        const battle = new Battle(quiet, liveSetup, () => roll);
        pick(battle, id);
        pick(battle, id);
        assert.equal(battle.rank(id), 2);
    }
});

test('火区按配置补算同一模拟帧内到期的灼烧次数', () => {
    const skills = liveSetup.skills.map(skill => skill.code === 'fire' ? {
        ...skill, params: { ...skill.params, damage: 1, damagePerRank: 0, durationMs: 100, tickMs: 1 },
    } : skill);
    const battle = new Battle(quiet, { ...liveSetup, skills }, () => 0);
    battle.ranks.fire = 1;
    battle.enemies.push(enemy(105));
    for (let i = 0; i < 8; i++) battle.step(1 / 60, 0, 0);
    assert.equal(battle.damageEvents.filter(event => event.source === 'fire').length, 100);
    assert.equal(battle.fireZones.length, 0);
});

test('霰火主武器将火力分散到扇形弹道', () => {
    const battle = new Battle(quiet, { ...setup, weaponAttack: { projectileCount: 3, spreadMilli: 240, hitLimit: 1, damageBps: 6000 } }, () => 0.5);
    battle.enemies.push(enemy(120));
    battle.step(1 / 60, 0, 0);
    assert.equal(battle.bullets.length, 3);
    const vertical = battle.bullets.map(bullet => bullet.dy).sort((a, b) => a - b);
    assert.ok(vertical[0] < -50 && Math.abs(vertical[1]) < 1 && vertical[2] > 50);
});

test('贯星枪穿过第一个目标，同一发不会重复伤害同一个敌人', () => {
    const battle = new Battle(quiet, { ...setup, weaponAttack: { projectileCount: 1, spreadMilli: 0, hitLimit: 2, damageBps: 10000 } }, () => 0.5);
    const targets = [enemy(55), enemy(105), enemy(155)];
    battle.enemies.push(...targets);
    for (let i = 0; i < 22; i++) battle.step(1 / 60, 0, 0);
    assert.deepEqual(targets.map(target => target.hp), [176, 176, 200]);
});
