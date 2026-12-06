import { GameResponseError } from './game-wire';
import type { GameSocket } from './game-socket';
import { CommandGMExecute } from './generated/commands';
import { GMExecuteRequestSchema, GMExecuteResponseSchema, GMResult } from './generated/gm_pb';
import type { GMExecuteRequest } from './generated/gm_pb';

export type GMAction = { name: string; label: string };

// 各模块提供自己的字段、动作和参数解析，界面根据定义生成表单。
export type GMModule = {
    name: string;
    fields: readonly { label: string; placeholder?: string; initialValue?: string }[];
    actions: readonly GMAction[];
    invalidInput: string;
    parse: (values: readonly string[]) => string | undefined;
};

export type GMOperation = {
    request: Pick<GMExecuteRequest, 'operationId' | 'action' | 'params'>;
    label: string;
};

const gmErrors: Partial<Record<GMResult, string>> = {
    [GMResult.GM_RESULT_DISABLED]: '服务端未启用 GM，请用 -gm 启动',
    [GMResult.GM_RESULT_LOGIN_REQUIRED]: '请重新登录后再试',
    [GMResult.GM_RESULT_UNKNOWN_ACTION]: '服务端未注册此 GM 命令',
    [GMResult.GM_RESULT_INVALID_ARGUMENT]: 'GM 命令参数无效',
};
const unknownCommandCode = 4;
const operationConflictCode = 13;

// 同一账号的未确认命令在连接中断后保留，重试时沿用原请求。
export class GMClient {
    private readonly pending = new Map<string, GMOperation>();

    hasPending(account: string | undefined): boolean {
        return account !== undefined && this.pending.has(account);
    }

    async execute(socket: Pick<GameSocket, 'request'>, account: string, operation?: GMOperation) {
        const current = this.pending.get(account) ?? operation;
        if (!current) {
            return undefined;
        }
        this.pending.set(account, current);
        try {
            const response = await socket.request(CommandGMExecute, GMExecuteRequestSchema, current.request, GMExecuteResponseSchema);
            this.pending.delete(account);
            const updated = response.result === GMResult.GM_RESULT_OK;
            const message = updated ? `${current.label}成功` : response.message || gmErrors[response.result] || `${current.label}失败`;
            return { message, updated };
        } catch (error) {
            if (error instanceof GameResponseError && error.code === unknownCommandCode) {
                this.pending.delete(account);
                return { message: '服务端尚未支持 GM，请更新后用 -gm 启动', updated: false };
            }
            if (error instanceof GameResponseError && error.code === operationConflictCode) {
                this.pending.delete(account);
                return { message: 'GM 操作已冲突，请核对结果后重试', updated: false };
            }
            throw error;
        }
    }
}
