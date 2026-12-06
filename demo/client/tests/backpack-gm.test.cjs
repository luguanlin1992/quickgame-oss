const assert = require('node:assert/strict');
const test = require('node:test');
const { backpackGM } = require('../temp/wire-test/backpack-gm.js');
const { GMClient } = require('../temp/wire-test/gm-client.js');
const { GameResponseError } = require('../temp/wire-test/game-wire.js');
const { CommandGMExecute } = require('../temp/wire-test/generated/commands.js');
const { GMResult } = require('../temp/wire-test/generated/gm_pb.js');

test('背包 GM 将正整数输入转换为对应的增删参数', () => {
    assert.equal(backpackGM.parse([' 1001 ', '0005']), '1001 5');
    assert.deepEqual(backpackGM.actions.map((action) => action.name), ['backpack.addItem', 'backpack.removeItem']);
    for (const bad of ['', '0', '-1', '1.5', '1e3', '2147483648']) {
        assert.equal(backpackGM.parse([bad, '1']), undefined);
        assert.equal(backpackGM.parse(['1001', bad]), undefined);
    }
});

test('GM 重连后按账号重试原操作，收到结果后清除待确认状态', async () => {
    const gm = new GMClient();
    const operation = { request: { operationId: 'op-1', action: 'backpack.addItem', params: '1001 5' }, label: '添加道具' };
    const sent = [];
    const socket = {
        request: async (command, _input, payload) => {
            assert.equal(command, CommandGMExecute);
            sent.push(payload);
            if (sent.length === 1) throw new Error('连接已关闭');
            return { result: GMResult.GM_RESULT_OK };
        },
    };
    await assert.rejects(gm.execute(socket, '账号甲', operation), /连接已关闭/);
    assert.equal(gm.hasPending('账号甲'), true);
    assert.equal(await gm.execute(socket, '账号乙'), undefined);
    assert.deepEqual(await gm.execute(socket, '账号甲'), { message: '添加道具成功', updated: true });
    assert.deepEqual(sent, [operation.request, operation.request]);
    assert.equal(gm.hasPending('账号甲'), false);
});

test('旧服务端明确拒绝 GM 时不保留待确认操作', async () => {
    const gm = new GMClient();
    const operation = { request: { operationId: 'op-2', action: 'backpack.removeItem', params: '1001 5' }, label: '删除道具' };
    const socket = { request: async () => { throw new GameResponseError(4); } };
    assert.match((await gm.execute(socket, '账号甲', operation)).message, /服务端尚未支持 GM/);
    assert.equal(gm.hasPending('账号甲'), false);
});
