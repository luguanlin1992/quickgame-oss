const assert = require('node:assert/strict');
const { test } = require('node:test');
const { BattleSounds } = require('../temp/wire-test/battle-sounds.js');

test('持续存在的战斗事件只播放一次，同类密集事件限频', () => {
    const sounds = new BattleSounds();
    const shot = { kind: 'shot', start: 1 };
    const anotherShot = { kind: 'shot', start: 1.02 };
    const play = [];
    const collect = (effects, time) => sounds.update(effects, time, sound => play.push(sound));
    collect([shot, anotherShot], 1.02);
    collect([shot, anotherShot], 1.22);
    collect([{ kind: 'shot', start: 1.24 }, { kind: 'hurt', start: 1.24 }], 1.24);
    assert.deepEqual(play, ['shot', 'shot', 'hurt']);
    sounds.reset();
    collect([shot], 1);
    assert.deepEqual(play, ['shot', 'shot', 'hurt', 'shot']);
});
