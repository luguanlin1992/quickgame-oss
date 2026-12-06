import { Battle } from './campaign-battle';
import type { Chapter } from './campaign-battle';
import type { CampaignBattleSetup } from './generated/campaign_pb';

const step = 1 / 60;
const stepsPerFrame = 3;
const choiceMask = 3;
const choiceShift = 4;
const tokenShift = 6;
const tokenMask = 1023;

function seededRandom(seed: number): () => number {
    let state = seed >>> 0;
    return () => {
        state = (state + 0x6d2b79f5) >>> 0;
        let value = Math.imul(state ^ (state >>> 15), state | 1);
        value ^= value + Math.imul(value ^ (value >>> 7), value | 61);
        return ((value ^ (value >>> 14)) >>> 0) / 4294967296;
    };
}

export function packMovement(dx: number, dy: number): number {
    return (dx < -0.16 ? 1 : dx > 0.16 ? 2 : 0) | (dy > 0.16 ? 4 : dy < -0.16 ? 8 : 0);
}

export class CoopCampaign {
    readonly battle: Battle;

    constructor(chapter: Chapter, setup: CampaignBattleSetup, seed: number) {
        if (chapter.mapType !== 'coop') throw new Error('请选择合作关卡');
        this.battle = new Battle(chapter, setup, seededRandom(seed), 2);
    }

    upgradeInput(slot: number, index: number): number {
        return this.battle.asPlayer(slot, () => this.battle.choices[index] ?
            ((this.battle.upgradeToken & tokenMask) << tokenShift) | ((index + 1) << choiceShift) : 0);
    }

    step(inputs: readonly [number, number]): void {
        if (this.battle.phase === 'upgrade') {
            inputs.forEach((value, slot) => this.battle.asPlayer(slot, () => {
                const index = ((value >>> choiceShift) & choiceMask) - 1;
                if ((value >>> tokenShift) !== (this.battle.upgradeToken & tokenMask)) return;
                const choice = this.battle.choices[index];
                if (choice) this.battle.choose(choice.id);
            }));
            return;
        }
        const movements = inputs.map(value => ({
            x: Number(!!(value & 2)) - Number(!!(value & 1)),
            y: Number(!!(value & 4)) - Number(!!(value & 8)),
        }));
        for (let i = 0; i < stepsPerFrame; i++) this.battle.stepParty(step, movements);
    }
}
