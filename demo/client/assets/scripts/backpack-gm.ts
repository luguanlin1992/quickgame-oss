import type { GMModule } from './gm-client';

function positiveInt32(value: string | undefined): number | undefined {
    const input = value?.trim() ?? '';
    const number = Number(input);
    return /^\d+$/.test(input) && number > 0 && number <= 0x7fffffff ? number : undefined;
}

export const backpackGM: GMModule = {
    name: '背包',
    fields: [{ label: '道具 ID', placeholder: '如 1001' }, { label: '数量', initialValue: '1' }],
    actions: [
        { name: 'backpack.addItem', label: '添加道具' },
        { name: 'backpack.removeItem', label: '删除道具' },
    ],
    invalidInput: '请输入有效的道具 ID 和数量（正整数）',
    parse([item, quantity]) {
        const id = positiveInt32(item);
        const count = positiveInt32(quantity);
        return id && count ? `${id} ${count}` : undefined;
    },
};
