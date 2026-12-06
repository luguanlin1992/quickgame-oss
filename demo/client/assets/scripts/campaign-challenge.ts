import type { Chapter } from './campaign-battle';
import type { CampaignBattleSetup } from './generated/campaign_pb';

export function challengeBattle(chapter: Chapter, setup: CampaignBattleSetup): { chapter: Chapter; setup: CampaignBattleSetup } {
    const modifiers = setup.progression?.modifiers;
    const healthBps = modifiers?.challengeHealthBps ?? 11500;
    const bossHealthBps = modifiers?.challengeBossHealthBps ?? 13000;
    const damageBps = modifiers?.challengeDamageBps ?? 11500;
    const recoveryBps = modifiers?.challengeBossRecoveryBps ?? 8500;
    const waveExtra = modifiers?.challengeWaveExtra ?? 1;
    return {
        chapter: {
            ...chapter,
            challenge: true,
            name: `${chapter.name} · 高难`,
            bossRecovery: chapter.bossRecovery * recoveryBps / 10000,
            waves: chapter.waves.map(wave => ({ ...wave, amount: wave.amount + waveExtra })),
        },
        setup: {
            ...setup,
            monsters: setup.monsters.map(monster => ({
                ...monster,
                health: Math.ceil(monster.health * (monster.kind === 'boss' ? bossHealthBps : healthBps) / 10000),
                damage: Math.ceil(monster.damage * damageBps / 10000),
            })),
        },
    };
}
