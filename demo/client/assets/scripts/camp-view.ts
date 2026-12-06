import { playSound } from './game-audio';
import { BlockInputEvents, Button, Color, EditBox, EventTouch, Graphics, Label, Mask, Node, resources, ScrollView, Sprite, SpriteFrame, Tween, tween, UIOpacity, UITransform, Vec2, Vec3 } from 'cc';
import type { Chapter } from './campaign-battle';
import type { BackpackSlot, BackpackState, EquippedItem } from './generated/backpack_pb';
import type { GMAction, GMModule } from './gm-client';
import type { TalentState } from './generated/talent_pb';
import { beamFrame, glowResources } from './ui-glow';
import { useIOSInlineInput } from './ios-inline-input';

export const campWidth = 420;
export const campHeight = 728;
const slotColumns = 5;
const slotSize = 66;
const slotRowHeight = 72;
const roomySlotColumns = 4;
const maxFiveColumnPitch = 102;
const costRowHeight = 45;
const listWidth = 368;
const listHeight = 294;
const gridWidth = 380;
const gridPadding = 6;
const gridNavGap = 10;
const slotListTop = -53;

const ink = new Color('#172730');
const paper = new Color('#F6EFDB');
const cream = new Color('#FFFAEC');
const muted = new Color('#53645E');
const teal = new Color('#253F40');
const mint = new Color('#C2D6BC');
const gold = new Color('#FFBF52');
const rust = new Color('#943D25');
const line = new Color('#D6CBB1');
const qualityNames: Record<number, string> = { 1: '普通', 2: '精良', 3: '史诗' };
const qualityColors: Record<number, Color> = { 2: new Color('#268162'), 3: new Color('#82569C') };
const qualityFills: Record<number, Color> = { 2: new Color('#D7EEDB'), 3: new Color('#E9DCF4') };
const loadoutNavy = new Color('#20323F');
const loadoutBlue = new Color('#324E60');
const equipmentNames: Record<string, string> = { weapon: '武器', shield: '盾牌', armor: '护甲' };
export const lobbyOutline = new Color('#37233D');
export const lobbyWhite = new Color('#FFF9EC');
export const lobbyGold = new Color('#FFDA45');
export const lobbyPurple = new Color('#493553');

type MapLight = {
    name: string;
    x: number; y: number;
    width: number; height: number;
    tint: string;
    period: number; phase: number;
    intensity: number;
    angle?: number;
    beam?: boolean;
    sweep?: number;
};

// 以原图左上角为原点，光斑跟随插画缩放和轮播。
const chapterLightLayouts: Partial<Record<number, readonly MapLight[]>> = {
    1: [
        { name: '路灯光束', x: 622, y: 105, width: 154, height: 103, tint: '#FFCC69', period: 3.2, phase: 0.18, intensity: 0.7, angle: -103, beam: true },
        { name: '路灯', x: 622, y: 104, width: 106, height: 72, tint: '#FFD277', period: 3.2, phase: 0.18, intensity: 1 },
        { name: '左车灯光束', x: 573, y: 321, width: 184, height: 69, tint: '#FFF0AC', period: 2.4, phase: 0.35, intensity: 0.92, angle: -157, beam: true },
        { name: '右车灯光束', x: 619, y: 337, width: 182, height: 76, tint: '#FFF0AC', period: 2.4, phase: 0.35, intensity: 0.92, angle: -157, beam: true },
        { name: '左车灯', x: 573, y: 321, width: 82, height: 69, tint: '#FFF5CD', period: 2.4, phase: 0.35, intensity: 1 },
        { name: '右车灯', x: 619, y: 337, width: 82, height: 69, tint: '#FFF5CD', period: 2.4, phase: 0.35, intensity: 1 },
    ],
    2: [
        { name: '列车左灯光束', x: 337, y: 381, width: 157, height: 63, tint: '#FFD57D', period: 2.6, phase: 0.24, intensity: 0.95, angle: -157, beam: true },
        { name: '列车右灯光束', x: 381, y: 390, width: 169, height: 70, tint: '#FFD57D', period: 2.6, phase: 0.24, intensity: 0.95, angle: -157, beam: true },
        { name: '列车左灯', x: 337, y: 381, width: 98, height: 76, tint: '#FFEAB1', period: 2.6, phase: 0.24, intensity: 1 },
        { name: '列车右灯', x: 381, y: 390, width: 98, height: 76, tint: '#FFEAB1', period: 2.6, phase: 0.24, intensity: 1 },
        { name: '列车窗光', x: 364, y: 354, width: 152, height: 103, tint: '#65D9FF', period: 3.6, phase: 0.42, intensity: 0.78 },
    ],
    3: [
        { name: '扫描光束', x: 408, y: 259, width: 193, height: 84, tint: '#53FFD4', period: 3.0, phase: 0.16, intensity: 0.94, angle: -100, beam: true, sweep: 42 },
        { name: '左门禁灯', x: 336, y: 256, width: 132, height: 153, tint: '#FF9E39', period: 1.8, phase: 0.00, intensity: 1 },
        { name: '右门禁灯', x: 483, y: 278, width: 132, height: 153, tint: '#FF9E39', period: 1.8, phase: 0.50, intensity: 1 },
        { name: '观察窗光', x: 246, y: 226, width: 194, height: 132, tint: '#36FBD1', period: 3.9, phase: 0.23, intensity: 0.83, angle: -17 },
    ],
    4: [
        { name: '环境光源', x: 307, y: 283, width: 93, height: 86, tint: '#57FFF0', period: 2.4, phase: 0.0, intensity: 0.67 },
        { name: '环境光源', x: 419, y: 258, width: 125, height: 113, tint: '#67F9E1', period: 3.1, phase: 0.31, intensity: 0.85 },
        { name: '环境光源', x: 668, y: 168, width: 93, height: 86, tint: '#FFE485', period: 3.8, phase: 0.62, intensity: 0.67 },
        { name: '扫掠光束', x: 307, y: 283, width: 166, height: 65, tint: '#57FFF0', period: 4.2, phase: 0.13, intensity: 0.5, angle: -105, beam: true, sweep: 22 },
    ],
    5: [
        { name: '环境光源', x: 522, y: 26, width: 93, height: 86, tint: '#FFCC59', period: 2.7, phase: 0.0, intensity: 0.67 },
        { name: '环境光源', x: 348, y: 193, width: 125, height: 113, tint: '#FF9854', period: 3.4, phase: 0.31, intensity: 0.85 },
        { name: '环境光源', x: 704, y: 353, width: 93, height: 86, tint: '#FFBC52', period: 4.1, phase: 0.62, intensity: 0.67 },
        { name: '扫掠光束', x: 522, y: 26, width: 166, height: 65, tint: '#FFCC59', period: 4.2, phase: 0.13, intensity: 0.5, angle: -105, beam: true, sweep: 22 },
    ],
    6: [
        { name: '环境光源', x: 428, y: 170, width: 93, height: 86, tint: '#FF87F7', period: 2.1, phase: 0.0, intensity: 0.67 },
        { name: '环境光源', x: 168, y: 150, width: 125, height: 113, tint: '#57EDFF', period: 2.8, phase: 0.31, intensity: 0.85 },
        { name: '环境光源', x: 646, y: 232, width: 93, height: 86, tint: '#A780FF', period: 3.5, phase: 0.62, intensity: 0.67 },
    ],
    7: [
        { name: '环境光源', x: 247, y: 35, width: 93, height: 86, tint: '#7AF4FF', period: 2.4, phase: 0.0, intensity: 0.67 },
        { name: '环境光源', x: 558, y: 41, width: 125, height: 113, tint: '#69DDFF', period: 3.1, phase: 0.31, intensity: 0.85 },
        { name: '环境光源', x: 609, y: 348, width: 93, height: 86, tint: '#6BD9FF', period: 3.8, phase: 0.62, intensity: 0.67 },
        { name: '扫掠光束', x: 247, y: 35, width: 166, height: 65, tint: '#7AF4FF', period: 4.2, phase: 0.13, intensity: 0.5, angle: -105, beam: true, sweep: 22 },
    ],
    8: [
        { name: '环境光源', x: 414, y: 80, width: 93, height: 86, tint: '#FFAA4D', period: 2.7, phase: 0.0, intensity: 0.67 },
        { name: '环境光源', x: 383, y: 274, width: 125, height: 113, tint: '#FF7234', period: 3.4, phase: 0.31, intensity: 0.85 },
        { name: '环境光源', x: 560, y: 371, width: 93, height: 86, tint: '#FF883D', period: 4.1, phase: 0.62, intensity: 0.67 },
    ],
    9: [
        { name: '环境光源', x: 390, y: 58, width: 93, height: 86, tint: '#6CCEFF', period: 2.1, phase: 0.0, intensity: 0.67 },
        { name: '环境光源', x: 466, y: 104, width: 125, height: 113, tint: '#85DCFF', period: 2.8, phase: 0.31, intensity: 0.85 },
        { name: '环境光源', x: 466, y: 209, width: 93, height: 86, tint: '#B17CFF', period: 3.5, phase: 0.62, intensity: 0.67 },
    ],
    10: [
        { name: '环境光源', x: 401, y: 61, width: 93, height: 86, tint: '#FF79D8', period: 2.4, phase: 0.0, intensity: 0.67 },
        { name: '环境光源', x: 402, y: 257, width: 125, height: 113, tint: '#FF48CB', period: 3.1, phase: 0.31, intensity: 0.85 },
        { name: '环境光源', x: 542, y: 359, width: 93, height: 86, tint: '#FF70D9', period: 3.8, phase: 0.62, intensity: 0.67 },
        { name: '扫掠光束', x: 401, y: 61, width: 166, height: 65, tint: '#FF79D8', period: 4.2, phase: 0.13, intensity: 0.5, angle: -105, beam: true, sweep: 22 },
    ],
};

type Material = { id: number; required: number; owned: number };
export type CampSection = 'shop' | 'backpack' | 'home' | 'challenge' | 'evolution';
export type CampScreen = CampSection | 'expand' | 'gm';
type CampState = {
    screen: CampScreen;
    roleName: string;
    backpack?: BackpackState;
    equipment: readonly EquippedItem[];
    materials: Material[];
    selectedSlot?: number;
    selectedEquipmentSlot?: string;
    busy: boolean;
    message: string;
    gmPending: boolean;
    chapter?: Chapter;
    chapterIndex: number;
    chapterCount: number;
    chapterCleared: boolean;
    chapterUnlocked: boolean;
    campaignReady: boolean;
    campaignMessage: string;
    challenges: readonly Chapter[];
    talents?: TalentState;
};
type CampActions = {
    home: () => void;
    campaign: () => void;
    switchCampaignStage: (direction: -1 | 1) => void;
    coop: () => void;
    challenge: (stageId: number) => void;
    refreshCampaign: () => void;
    talent: (id: string) => void;
    reloadTalents: () => void;
    backpack: () => void;
    section: (section: 'shop' | 'challenge' | 'evolution') => void;
    logout: () => void;
    refresh: () => void;
    select: (slot?: number) => void;
    selectEquipped: (slot: string) => void;
    move: (from: number, to: number) => void;
    organize: () => void;
    expand: () => void;
    equip: () => void;
    unequip: () => void;
    upgrade: () => void;
    merge: () => void;
    gm: () => void;
    retryGM: () => void;
    executeGM: (module: GMModule, action: GMAction, values: string[]) => void;
};

export function node(parent: Node, name: string, x: number, y: number, width: number, height: number): Node {
    const child = new Node(name);
    child.layer = parent.layer;
    child.setPosition(x, y);
    child.addComponent(UITransform).setContentSize(width, height);
    parent.addChild(child);
    return child;
}

export function verticalList(parent: Node, name: string, y = -33, width = listWidth, height = listHeight) {
    const viewport = node(parent, name, 0, y, width, height);
    viewport.active = false;
    viewport.addComponent(Mask);
    const content = node(viewport, '列表内容', 0, height / 2, width, 0);
    const size = content.getComponent(UITransform)!;
    size.setAnchorPoint(0.5, 1);
    const scroll = viewport.addComponent(ScrollView);
    scroll.horizontal = false;
    scroll.content = content;
    viewport.active = true;
    return { scroll, content, size };
}

function resizeList(list: ReturnType<typeof verticalList>, height: number, entering: boolean): void {
    if (list.size.height !== height || entering) {
        list.scroll.stopAutoScroll();
        list.size.height = height;
        if (entering) {
            list.scroll.scrollToTop();
        }
    }
}

export function rect(g: Graphics, x: number, y: number, width: number, height: number, color: Color, radius: number): void {
    g.fillColor = color;
    g.roundRect(x, y, width, height, radius);
    g.fill();
}

export function card(parent: Node, x: number, y: number, width: number, height: number, color: Color, radius = 12): Node {
    const child = node(parent, '面板', x, y, width, height);
    rect(child.addComponent(Graphics), -width / 2, -height / 2, width, height, color, radius);
    return child;
}

export function label(parent: Node, text: string, x: number, y: number, width: number, size: number, color = ink, bold = false): Label {
    const child = node(parent, '文字', x, y, width, size + 9);
    const result = child.addComponent(Label);
    result.string = text;
    result.color = color;
    result.fontSize = size;
    result.lineHeight = size + 4;
    result.isBold = bold;
    result.horizontalAlign = Label.HorizontalAlign.CENTER;
    result.verticalAlign = Label.VerticalAlign.CENTER;
    result.enableWrapText = false;
    result.overflow = Label.Overflow.SHRINK;
    return result;
}

export function button(parent: Node, name: string, x: number, y: number, width: number, height: number,
    action: () => void, color = cream, textColor = ink) {
    const child = card(parent, x, y, width, height, color, 9);
    child.name = name;
    const text = label(child, name, 0, 0, width - 12, 17, textColor, true);
    const control = child.addComponent(Button);
    control.transition = Button.Transition.SCALE;
    control.target = child;
    child.on(Button.EventType.CLICK, () => {
        playSound('click');
        action();
    });
    return { control, text };
}

function polygon(g: Graphics, color: Color, points: [number, number][]): void {
    g.fillColor = color;
    const [first, ...rest] = points;
    g.moveTo(...first);
    for (const point of rest) {
        g.lineTo(...point);
    }
    g.close();
    g.fill();
}

export function circle(g: Graphics, x: number, y: number, radius: number, color: Color): void {
    g.fillColor = color;
    g.circle(x, y, radius);
    g.fill();
}

function drawItem(g: Graphics, itemId?: number): void {
    g.clear();
    switch (itemId) {
        case 1001:
            rect(g, -7, 7, 14, 8, ink, 2);
            rect(g, -10, -13, 20, 24, rust, 6);
            rect(g, -7, -10, 14, 14, new Color('#F48669'), 4);
            rect(g, -6, -2, 3, 9, cream, 1);
            break;
        case 1002:
            circle(g, 1, -1, 13, rust);
            circle(g, 0, 1, 11, gold);
            polygon(g, rust, [[0, 8], [5, 1], [0, -6], [-5, 1]]);
            break;
        case 1003:
            rect(g, -15, -10, 30, 20, teal, 4);
            rect(g, -13, -8, 26, 16, mint, 3);
            circle(g, -13, 0, 3, cream);
            circle(g, 13, 0, 3, cream);
            rect(g, -5, -1.5, 10, 3, teal, 1);
            rect(g, -1.5, -5, 3, 10, teal, 1);
            break;
        case 1004:
            polygon(g, rust, [[-13, -13], [-7, -12], [11, 6], [13, 14], [5, 12], [-12, -6]]);
            polygon(g, gold, [[-6, -3], [-2, -7], [9, 5], [11, 11], [5, 9]]);
            polygon(g, ink, [[-12, 0], [-9, 3], [3, -9], [0, -12]]);
            break;
        case 1005:
            polygon(g, teal, [[-12, 11], [0, 14], [12, 11], [10, -4], [0, -14], [-10, -4]]);
            polygon(g, gold, [[-8, 8], [0, 10], [8, 8], [6, -3], [0, -9], [-6, -3]]);
            circle(g, 0, 1, 3, rust);
            break;
        case 1006:
            polygon(g, rust, [[-14, 8], [-6, 14], [0, 8], [6, 14], [14, 8], [9, 0], [9, -13], [-9, -13], [-9, 0]]);
            rect(g, -8, -6, 16, 4, gold, 1);
            break;
        case 1007:
            rect(g, -15, -1, 30, 10, rust, 2);
            rect(g, -11, -11, 8, 14, ink, 2);
            rect(g, 2, 0, 13, 3, gold, 1);
            rect(g, 2, 5, 13, 2, gold, 1);
            break;
        case 1008:
            rect(g, -15, 0, 30, 7, teal, 2);
            rect(g, -10, -10, 7, 14, ink, 2);
            rect(g, -7, 4, 22, 2, mint, 1);
            circle(g, -2, 3, 3, gold);
            break;
        case 1009:
            polygon(g, teal, [[-12, 0], [-6, 11], [6, 11], [12, 0], [6, -11], [-6, -11]]);
            circle(g, 0, 0, 5, gold);
            break;
        case undefined:
            rect(g, -4, -1, 8, 2, line, 1);
            break;
        default:
            polygon(g, teal, [[0, 14], [13, 7], [13, -7], [0, -14], [-13, -7], [-13, 7]]);
            polygon(g, mint, [[0, 11], [10, 5], [0, -1], [-10, 5]]);
            rect(g, -1, -10, 2, 9, mint, 1);
    }
}

function drawBackpack(g: Graphics): void {
    rect(g, -8, 14, 16, 10, gold, 4);
    rect(g, -5, 16, 10, 5, teal, 2);
    rect(g, -19, -19, 38, 38, gold, 9);
    rect(g, -16, -16, 32, 31, new Color('#E58B35'), 7);
    rect(g, -12, -14, 24, 13, gold, 5);
    rect(g, -7, 3, 14, 3, ink, 1);
    rect(g, -2, 0, 4, 4, cream, 1);
}

type LobbyIcon = 'profile' | 'backpack' | 'shop' | 'coop' | 'battle' | 'challenge' | 'evolution' | 'logout';

function lobbyIcon(parent: Node, icon: LobbyIcon, x: number, y: number, scale = 1): void {
    const child = node(parent, icon, x, y, 44, 44);
    child.setScale(scale, scale, 1);
    const g = child.addComponent(Graphics);
    const blue = new Color('#76E0F2');
    const purple = new Color('#BA9CF9');
    switch (icon) {
        case 'profile':
            rect(g, -17, -19, 34, 25, lobbyOutline, 9);
            rect(g, -13, -15, 26, 19, new Color('#62B6AA'), 7);
            circle(g, 0, 6, 14, lobbyOutline);
            circle(g, 0, 5, 10, new Color('#FFD298'));
            rect(g, -13, 8, 26, 10, lobbyOutline, 5);
            rect(g, -9, 11, 18, 5, lobbyGold, 2);
            circle(g, -3, 3, 1.5, lobbyOutline);
            circle(g, 4, 3, 1.5, lobbyOutline);
            break;
        case 'backpack':
            rect(g, -21, -21, 42, 42, lobbyOutline, 11);
            rect(g, -10, 15, 20, 11, lobbyOutline, 5);
            drawBackpack(g);
            break;
        case 'shop':
            rect(g, -19, -22, 38, 35, lobbyOutline, 5);
            rect(g, -15, -18, 30, 28, new Color('#FFD298'), 3);
            rect(g, -11, -11, 12, 12, lobbyPurple, 2);
            rect(g, 4, -18, 8, 19, lobbyPurple, 2);
            polygon(g, lobbyOutline, [[-23, 4], [-17, 22], [17, 22], [23, 4], [18, -2], [-18, -2]]);
            polygon(g, lobbyGold, [[-19, 5], [-14, 18], [14, 18], [19, 5]]);
            polygon(g, new Color('#EF7652'), [[-10, 5], [-7, 18], [-2, 18], [-3, 5]]);
            polygon(g, new Color('#EF7652'), [[5, 5], [4, 18], [9, 18], [12, 5]]);
            break;
        case 'coop':
            rect(g, -22, -17, 27, 22, lobbyOutline, 8);
            rect(g, -18, -13, 19, 14, blue, 5);
            circle(g, -10, 10, 12, lobbyOutline);
            circle(g, -10, 10, 8, blue);
            rect(g, -5, -21, 28, 23, lobbyOutline, 8);
            rect(g, -1, -17, 20, 15, purple, 5);
            circle(g, 10, 6, 12, lobbyOutline);
            circle(g, 10, 6, 8, purple);
            break;
        case 'battle':
            polygon(g, lobbyOutline, [[-19, -15], [7, 20], [22, 22], [20, 7], [-11, -22]]);
            polygon(g, lobbyWhite, [[-8, -8], [9, 15], [17, 17], [15, 9], [-4, -11]]);
            polygon(g, blue, [[-5, -10], [17, 17], [15, 9], [-4, -11]]);
            polygon(g, lobbyOutline, [[-19, -3], [-14, 2], [1, -14], [-4, -19]]);
            polygon(g, new Color('#F4902A'), [[-16, -4], [-13, -1], [-2, -14], [-5, -16]]);
            break;
        case 'challenge':
            rect(g, -22, 0, 44, 17, lobbyOutline, 6);
            rect(g, -18, 4, 36, 9, purple, 3);
            polygon(g, lobbyOutline, [[-16, 22], [16, 22], [15, 4], [9, -5], [4, -8], [4, -13], [14, -13],
                [16, -22], [-16, -22], [-14, -13], [-4, -13], [-4, -8], [-9, -5], [-15, 4]]);
            polygon(g, lobbyGold, [[-12, 18], [12, 18], [11, 5], [6, -2], [0, -5], [-6, -2], [-11, 5]]);
            rect(g, -10, -18, 20, 4, lobbyGold, 2);
            circle(g, 0, 9, 4, lobbyWhite);
            break;
        case 'evolution':
            polygon(g, lobbyOutline, [[0, 24], [23, 5], [23, -5], [13, -5], [13, -22], [-13, -22], [-13, -5], [-23, -5], [-23, 5]]);
            polygon(g, new Color('#8CE1A8'), [[0, 19], [19, 3], [19, -1], [9, -1], [9, -17], [-9, -17], [-9, -1], [-19, -1], [-19, 3]]);
            polygon(g, lobbyWhite, [[-9, 4], [0, 13], [9, 4], [5, 4], [0, 8], [-5, 4]]);
            break;
        case 'logout':
            rect(g, -17, -15, 18, 30, lobbyWhite, 3);
            rect(g, -13, -11, 11, 22, lobbyPurple, 2);
            polygon(g, lobbyWhite, [[-6, -3], [8, -3], [8, -9], [18, 0], [8, 9], [8, 3], [-6, 3]]);
            break;
    }
}

export function lobbyText(parent: Node, text: string, x: number, y: number, width: number, size: number, color = lobbyWhite): Label {
    const title = label(parent, text, x, y, width, size, color, true);
    title.enableOutline = true;
    title.outlineColor = lobbyOutline;
    title.outlineWidth = size >= 25 ? 3 : 2;
    return title;
}

function lobbyControl(parent: Node, name: string, x: number, y: number, width: number, height: number, action: () => void): Button {
    const child = node(parent, name, x, y, width, height);
    const control = child.addComponent(Button);
    control.transition = Button.Transition.SCALE;
    control.zoomScale = 0.94;
    control.target = child;
    child.on(Button.EventType.CLICK, () => {
        playSound('click');
        action();
    });
    return control;
}

function lobbyTab(parent: Node, name: string, icon: LobbyIcon, x: number, action: () => void) {
    const control = lobbyControl(parent, name, x, 0, 80, 62, action);
    const selected = card(control.node, 0, 2, 78, 62, lobbyOutline, 10);
    card(selected, 0, 3, 72, 52, new Color('#754459'), 8);
    rect(selected.getComponent(Graphics)!, -24, -28, 48, 4, lobbyGold, 2);
    lobbyIcon(control.node, icon, 0, 10, 0.77);
    const text = lobbyText(control.node, name, 0, -18, 72, 15);
    return { control, text, selected };
}

function lobbyPlaceholder(parent: Node, name: string, icon: LobbyIcon, message: string): Node {
    const panel = card(parent, 0, 102, 372, 302, cream, 16);
    panel.name = name;
    const badge = card(panel, 0, 55, 104, 104, lobbyPurple, 24);
    lobbyIcon(badge, icon, 0, 0, 1.55);
    label(panel, message, 0, -43, 320, 23, ink, true);
    return panel;
}

export function lobbyBackground(parent: Node, fullScreen = false): void {
    if (!fullScreen) card(parent, 0, 0, campWidth, campHeight, lobbyOutline, 22);
    const sky = card(parent, 0, 0, fullScreen ? campWidth : 412, fullScreen ? campHeight : 720,
        new Color('#F59A31'), fullScreen ? 0 : 19);
    const g = sky.getComponent(Graphics)!;
    const light = new Color('#FFAF40');
    polygon(g, light, [[-203, 283], [203, 283], [203, 121], [-203, -151]]);
    polygon(g, new Color('#FFA23A'), [[-203, -93], [203, 175], [203, 107], [-203, -161]]);
    polygon(g, new Color('#EB872A'), [[-203, -215], [203, -114], [203, -324], [-203, -324]]);
    for (let row = 0; row < 6; row++) {
        for (let column = 0; column < 6 - row; column++) {
            circle(g, -184 + column * 13, 220 - row * 13, 2.4, new Color('#E99031'));
            circle(g, 184 - column * 13, -238 + row * 13, 2.4, new Color('#DB7825'));
        }
    }
}

function chapterArrow(parent: Node, direction: -1 | 1, action: () => void): Button {
    const control = lobbyControl(parent, direction < 0 ? '上一关' : '下一关', direction * 167, 129, 52, 54, action);
    card(control.node, 0, 0, 40, 40, lobbyOutline, 13);
    const face = card(control.node, 0, 2, 34, 32, lobbyPurple, 10);
    polygon(face.getComponent(Graphics)!, lobbyWhite, [
        [-5 * direction, 9], [6 * direction, 0], [-5 * direction, -9],
    ]);
    return control;
}

function drawCampRanger(parent: Node): void {
    const g = node(parent, '游骑兵', 0, 5, 126, 134).addComponent(Graphics);
    const steel = new Color('#78ABBF');
    const visor = new Color('#76E0F2');
    const scarf = new Color('#EF7652');
    g.fillColor = ink;
    g.ellipse(0, -65, 48, 8);
    g.fill();
    polygon(g, rust, [[-20, 23], [-56, 14], [-65, -2], [-44, 1], [-18, 12]]);
    polygon(g, scarf, [[-19, 23], [-53, 11], [-60, 3], [-45, 5], [-17, 15]]);
    rect(g, -25, -59, 21, 42, ink, 6);
    rect(g, 4, -59, 21, 42, ink, 6);
    rect(g, -21, -49, 13, 28, loadoutBlue, 4);
    rect(g, 8, -49, 13, 28, loadoutBlue, 4);
    rect(g, -32, -60, 26, 13, ink, 5);
    rect(g, 6, -60, 26, 13, ink, 5);
    polygon(g, ink, [[-28, 14], [28, 14], [40, -13], [24, -22], [18, -37], [-18, -37], [-24, -22], [-40, -13]]);
    polygon(g, loadoutBlue, [[-24, 10], [24, 10], [34, -12], [19, -16], [15, -32], [-15, -32], [-19, -16], [-34, -12]]);
    polygon(g, steel, [[-19, 10], [19, 10], [16, -12], [0, -19], [-16, -12]]);
    rect(g, -16, -28, 32, 5, ink, 2);
    rect(g, -5, -30, 10, 9, gold, 2);
    rect(g, -23, 8, 46, 13, rust, 6);
    rect(g, -20, 15, 40, 5, scarf, 2);
    rect(g, -35, 15, 70, 48, ink, 18);
    rect(g, -30, 20, 60, 38, loadoutBlue, 14);
    polygon(g, steel, [[-29, 42], [-22, 54], [12, 58], [26, 50], [12, 45]]);
    rect(g, -25, 24, 50, 19, ink, 7);
    rect(g, -20, 29, 40, 9, visor, 4);
    rect(g, -16, 34, 12, 2, cream, 1);
}

function paintBagTile(g: Graphics, width: number, height: number, occupied: boolean, quality = 0, selected = false): void {
    g.clear();
    const border = selected ? rust : qualityColors[quality] ?? line;
    const fill = selected ? gold : occupied ? qualityFills[quality] ?? cream : paper;
    rect(g, -width / 2, -height / 2, width, height, border, 9);
    rect(g, 2 - width / 2, 2 - height / 2, width - 4, height - 4, fill, 7);
}

function makeSlot(parent: Node, index: number) {
    const child = node(parent, `背包格子 ${index + 1}`, 0, 0, slotSize, slotSize);
    const frame = child.addComponent(Graphics);
    const iconNode = node(child, '道具图标', 0, 5, 34, 32);
    iconNode.setScale(1.16, 1.16, 1);
    const icon = iconNode.addComponent(Graphics);
    const quantity = label(child, '', 0, -22, 54, 12, teal, true);
    quantity.horizontalAlign = Label.HorizontalAlign.RIGHT;
    return { child, frame, icon, quantity };
}

function makeEquipmentCard(parent: Node, slot: string, name: string, x: number, y: number, action: () => void) {
    const control = lobbyControl(parent, name, x, y, 86, 69, action);
    const frame = control.node.addComponent(Graphics);
    const icon = node(control.node, '装备图标', 0, 5, 34, 32).addComponent(Graphics);
    const caption = label(control.node, name, 0, -22, 78, 12, ink, true);
    return { slot, name, control, frame, icon, caption };
}

function makeMaterialRow(parent: Node, index: number) {
    const box = card(parent, 0, -(index + 0.5) * costRowHeight, 354, 39, paper, 6);
    const icon = node(box, '道具图标', -150, 0, 32, 32).addComponent(Graphics);
    const name = label(box, '', -42, 0, 158, 16, ink, true);
    name.horizontalAlign = Label.HorizontalAlign.LEFT;
    const amount = label(box, '', 113, 0, 100, 17, teal, true);
    return { box, name, amount, icon };
}

function gmInput(parent: Node, config: GMModule['fields'][number], y: number, index: number): EditBox {
    label(parent, config.label, -105, y, 116, 17, ink, true);
    const frame = card(parent, 55, y, 212, 46, paper, 8);
    // EditBox 会给自身节点挂载 Sprite，底色绘制在父节点上。
    const field = node(frame, config.label, 0, 0, 212, 46);
    field.active = false;
    const input = field.addComponent(EditBox);
    input.inputMode = EditBox.InputMode.SINGLE_LINE;
    input.maxLength = -1;
    input.tabIndex = index;
    input.placeholder = config.placeholder ?? '';
    input.string = config.initialValue ?? '';
    field.active = true;
    for (const text of [input.textLabel, input.placeholderLabel]) {
        if (text) {
            text.fontSize = 18;
            text.lineHeight = 22;
            text.color = text === input.textLabel ? ink : muted;
            text.horizontalAlign = Label.HorizontalAlign.LEFT;
            text.verticalAlign = Label.VerticalAlign.CENTER;
            text.overflow = Label.Overflow.CLAMP;
            const transform = text.node.getComponent(UITransform)!;
            transform.setAnchorPoint(0, 1);
            transform.setContentSize(188, 46);
            text.node.setPosition(-94, 23);
        }
    }
    useIOSInlineInput(input, parent);
    return input;
}

class GMView {
    readonly root: Node;
    private readonly picker: Node;
    private readonly status: Label;
    private readonly moduleButtons: Button[] = [];
    private readonly forms: {
        box: Node;
        back: Button;
        inputs: EditBox[];
        actions: Button[];
        initialValues: string[];
    }[] = [];

    constructor(parent: Node, modules: readonly GMModule[], execute: CampActions['executeGM']) {
        this.root = node(parent, 'GM 内容', 0, 15, 396, 558);
        const listHeight = 70 + 58 * modules.length;
        this.picker = card(this.root, 0, 258 - listHeight / 2, 380, listHeight, cream);
        label(this.picker, '选择模块', 0, listHeight / 2 - 32, 340, 23, ink, true);
        this.status = label(this.root, '', 0, -241, 364, 16, teal, true);

        modules.forEach((module, index) => {
            const select = button(this.picker, module.name, 0, listHeight / 2 - 81 - 58 * index, 338, 44,
                () => this.select(index), teal, cream);
            this.moduleButtons.push(select.control);

            const formHeight = 146 + 60 * module.fields.length;
            const box = card(this.root, 0, 258 - formHeight / 2, 380, formHeight, cream);
            const back = button(box, '返回模块', -118, formHeight / 2 - 31, 108, 36, () => this.select(), paper);
            label(box, module.name, 48, formHeight / 2 - 31, 204, 24, ink, true);
            const initialValues = module.fields.map((field) => field.initialValue ?? '');
            const inputs = module.fields.map((field, i) =>
                gmInput(box, field, formHeight / 2 - 95 - i * 60, i));
            const actionWidth = 340 / module.actions.length;
            const actions = module.actions.map((action, i) => button(box, action.label,
                -170 + (i + 0.5) * actionWidth, -formHeight / 2 + 36, actionWidth - 8, 44,
                () => execute(module, action, inputs.map((input) => input.string)),
                i === 0 ? gold : teal, i === 0 ? ink : cream).control);
            this.forms.push({ box, back: back.control, inputs, actions, initialValues });
        });
        this.select();
    }

    reset(): void {
        this.select();
        for (const { inputs, initialValues } of this.forms) {
            inputs.forEach((input, index) => { input.string = initialValues[index]; });
        }
    }

    render(busy: boolean, pending: boolean, message: string): void {
        this.status.string = busy ? '正在处理…' : message || (pending ? '有待确认操作，点击右上角重试' : '');
        for (const control of this.moduleButtons) {
            control.interactable = !busy;
        }
        for (const { back, inputs, actions } of this.forms) {
            back.interactable = !busy;
            inputs.forEach((input) => { input.enabled = !busy && !pending; });
            actions.forEach((control) => { control.interactable = !busy && !pending; });
        }
    }

    private select(index?: number): void {
        this.picker.active = index === undefined;
        this.forms.forEach(({ box }, i) => { box.active = i === index; });
        const active = index === undefined ? this.picker : this.forms[index].box;
        this.status.node.setPosition(0, active.position.y - active.getComponent(UITransform)!.height / 2 - 27);
    }
}

export class CampView {
    readonly root: Node;
    private readonly home: Node;
    private readonly interior: Node;
    private readonly storage: Node;
    private readonly grid: Node;
    private readonly gridBackground: Graphics;
    private readonly loadout: Node;
    private readonly loadoutName: Label;
    private readonly inventoryCount: Label;
    private readonly expansionStats: Node;
    private readonly costs: Node;
    private readonly heading: Label;
    private readonly role: Label;
    private readonly portraitName: Label;
    private readonly summary: Label;
    private readonly subtitle: Label;
    private readonly capacityBar: Graphics;
    private readonly status: Label;
    private readonly detailCard: Node;
    private detailAnchor?: Node;
    private readonly detailIcon: Graphics;
    private readonly detailName: Label;
    private readonly detailMeta: Label;
    private readonly detailDescription: Label;
    private readonly detailAttributes: Label;
    private readonly tabs: Record<CampSection, ReturnType<typeof lobbyTab>>;
    private readonly nav: Node;
    private readonly homeBackground: Node;
    private readonly profile: Node;
    private readonly chapterLayout: Node;
    private readonly battleControls: Node;
    private readonly interiorBackground: Node;
    private readonly interiorHeader: Node;
    private readonly interiorPaper: Node;
    private readonly interiorBody: Node;
    private readonly shop: Node;
    private readonly challenge: Node;
    private readonly evolution: Node;
    private readonly openCoop: Button;
    private readonly challengeList: {
        title: Label;
        status: Label;
        refresh: ReturnType<typeof button>;
        rows: ReturnType<typeof button>[];
        pages: ReturnType<typeof button>[];
    };
    private readonly talentList: {
        points: Label;
        status: Label;
        refresh: ReturnType<typeof button>;
        rows: { name: Label; description: Label; action: ReturnType<typeof button> }[];
    };
    private challenges: readonly Chapter[] = [];
    private challengePage = 0;
    private static readonly challengesPerPage = 3;
    private talents?: TalentState;
    private readonly gm: GMView;
    private canOpenGM = false;
    private nameHold?: { id: number; elapsed: number };
    private readonly chapterPage: Node;
    private readonly chapterBadge: Label;
    private readonly chapterName: Label;
    private readonly chapterState: Label;
    private readonly chapterMaps = new Map<number, Node>();
    private readonly chapterLights: { sprite: Sprite; light: MapLight; color: Color }[] = [];
    private chapterLightTime = 0;
    private readonly chapterArrows: readonly Button[];
    private readonly campaignStatus: Label;
    private chapterIndex = -1;
    private chapterCanSwipe = false;
    private chapterTouch?: { id: number; origin: Vec2 };
    private readonly sortie: Button;
    private readonly sortieText: Label;
    private readonly sortieOpacity: UIOpacity;
    private readonly coop: Button;
    private readonly reload: ReturnType<typeof button>;
    private readonly retryGM: ReturnType<typeof button>;
    private readonly expand: ReturnType<typeof button>;
    private readonly equip: ReturnType<typeof button>;
    private readonly unequip: ReturnType<typeof button>;
    private readonly upgrade: ReturnType<typeof button>;
    private readonly merge: ReturnType<typeof button>;
    private readonly equipmentCards: ReturnType<typeof makeEquipmentCard>[];
    private readonly organize: ReturnType<typeof button>;
    private readonly confirm: ReturnType<typeof button>;
    private readonly slotList: ReturnType<typeof verticalList>;
    private readonly costList: ReturnType<typeof verticalList>;
    private readonly slots: ReturnType<typeof makeSlot>[] = [];
    private slotCapacity = 0;
    private slotPitch = slotRowHeight;
    private displayedSlotColumns = slotColumns;
    private selectedBagSlot?: number;
    private readonly dragPreview: ReturnType<typeof makeSlot>;
    private occupiedSlots = new Map<number, BackpackSlot>();
    private canDrag = false;
    private gesture?: { id: number; slot: number; item?: BackpackSlot; start: Vec2; startedAt: number };
    private readonly materialRows: ReturnType<typeof makeMaterialRow>[] = [];
    private screen?: CampState['screen'];

    constructor(parent: Node, private readonly actions: CampActions, gmModules: readonly GMModule[]) {
        this.root = node(parent, '游戏主界面', 0, 0, campWidth, campHeight);
        this.root.active = false;
        this.home = node(this.root, '营地内容', 0, 0, campWidth, campHeight);
        this.homeBackground = node(this.home, '营地背景', 0, 0, campWidth, campHeight);
        lobbyBackground(this.homeBackground);
        const profile = this.profile = card(this.home, 0, 319, 386, 61, lobbyOutline, 13);
        card(profile, 0, 3, 378, 48, lobbyPurple, 9);
        const avatar = card(profile, -160, 1, 48, 48, new Color('#F7B34D'), 10);
        lobbyIcon(avatar, 'profile', 0, 0, 0.88);
        this.portraitName = lobbyText(profile, '', -38, 1, 176, 22);
        this.portraitName.horizontalAlign = Label.HorizontalAlign.LEFT;
        const nameArea = node(profile, '角色名长按区域', -38, 1, 176, 48);
        const nameBounds = nameArea.getComponent(UITransform)!;
        const cancelNameHold = (event: EventTouch): void => {
            if (event.getID() === this.nameHold?.id) this.nameHold = undefined;
        };
        nameArea.on(Node.EventType.TOUCH_START, (event: EventTouch) => {
            const id = event.getID();
            if (id !== null && this.canOpenGM && !this.nameHold) this.nameHold = { id, elapsed: 0 };
        });
        nameArea.on(Node.EventType.TOUCH_MOVE, (event: EventTouch) => {
            if (!nameBounds.hitTest(event.getLocation(), event.windowId)) cancelNameHold(event);
        });
        nameArea.on(Node.EventType.TOUCH_END, cancelNameHold);
        nameArea.on(Node.EventType.TOUCH_CANCEL, cancelNameHold);
        nameArea.on(Node.EventType.ACTIVE_IN_HIERARCHY_CHANGED, () => {
            if (!nameArea.activeInHierarchy) this.nameHold = undefined;
        });
        const logout = lobbyControl(profile, '返回登录', 132, 2, 108, 46, actions.logout);
        card(logout.node, 0, 0, 100, 39, lobbyOutline, 8);
        lobbyIcon(logout.node, 'logout', -30, 0, 0.57);
        lobbyText(logout.node, '退出', 13, 0, 58, 16);

        this.chapterLayout = node(this.home, '主线选关', 0, 0, campWidth, campHeight);
        const chapterArea = node(this.chapterLayout, '主线关卡轮播', 0, 65, 412, 382);
        chapterArea.addComponent(Mask).type = Mask.Type.GRAPHICS_RECT;
        chapterArea.on(Node.EventType.TOUCH_START, this.beginChapterSwipe, this);
        chapterArea.on(Node.EventType.TOUCH_MOVE, this.trackChapterSwipe, this);
        chapterArea.on(Node.EventType.TOUCH_END, this.endChapterSwipe, this);
        chapterArea.on(Node.EventType.TOUCH_CANCEL, this.cancelChapterSwipe, this);
        this.chapterPage = node(chapterArea, '当前关卡', 0, 0, 400, 382);
        const chapterBadge = card(this.chapterPage, 0, 175, 114, 29, lobbyPurple, 9);
        this.chapterBadge = lobbyText(chapterBadge, '', 0, 0, 108, 16, lobbyGold);
        this.chapterName = lobbyText(this.chapterPage, '主线关卡', 0, 133, 348, 35);
        const shadow = node(this.chapterPage, '地图投影', 0, -128, 284, 64).addComponent(Graphics);
        shadow.fillColor = new Color('#AD551D55');
        shadow.ellipse(0, 0, 141, 28);
        shadow.fill();
        for (let id = 0; id <= 10; id++) {
            const asset = id ? `campaign/maps/stage-${id}` : 'camp/camp-map';
            const art = node(this.chapterPage, asset, 0, -14, 342, 236);
            const sprite = art.addComponent(Sprite);
            sprite.sizeMode = Sprite.SizeMode.CUSTOM;
            art.active = id === 0;
            this.chapterMaps.set(id, art);
            resources.load(`${asset}/spriteFrame`, SpriteFrame, (error, frame) => {
                if (!error && art.isValid) {
                    const ratio = Math.min(342 / frame.originalSize.width, 236 / frame.originalSize.height);
                    art.getComponent(UITransform)!.setContentSize(frame.originalSize.width * ratio, frame.originalSize.height * ratio);
                    sprite.spriteFrame = frame;
                    this.addChapterLights(art, id);
                }
            });
        }
        const chapterState = card(this.chapterPage, 0, -169, 136, 32, lobbyPurple, 10);
        this.chapterState = lobbyText(chapterState, '', 0, 0, 129, 15);
        this.chapterArrows = [
            chapterArrow(this.chapterLayout, -1, () => actions.switchCampaignStage(-1)),
            chapterArrow(this.chapterLayout, 1, () => actions.switchCampaignStage(1)),
        ];
        this.battleControls = node(this.home, '出战操作', 0, 0, campWidth, campHeight);
        this.campaignStatus = lobbyText(this.battleControls, '', -34, -184, 248, 16);

        this.coop = lobbyControl(this.battleControls, '双人合作', 146, -146, 98, 80, actions.coop);
        const coopBadge = card(this.coop.node, 0, 11, 57, 52, lobbyOutline, 14);
        card(coopBadge, 0, 3, 49, 42, new Color('#7953AF'), 10);
        lobbyIcon(coopBadge, 'coop', 0, 3, 0.82);
        lobbyText(this.coop.node, '双人合作', 0, -27, 96, 16);

        this.sortie = lobbyControl(this.battleControls, '主线出战', 0, -238, 264, 79, actions.campaign);
        this.sortieOpacity = this.sortie.node.addComponent(UIOpacity);
        const sortieFace = card(this.sortie.node, 0, 0, 264, 79, lobbyOutline, 16);
        card(sortieFace, 0, 0, 255, 70, new Color('#C77323'), 12);
        const shine = card(sortieFace, 0, 5, 255, 59, lobbyGold, 11);
        rect(shine.getComponent(Graphics)!, -111, 17, 222, 6, new Color('#FFF18A'), 3);
        lobbyIcon(this.sortie.node, 'battle', -90, 4);
        this.sortieText = lobbyText(this.sortie.node, '主线出战', 16, 5, 153, 30);
        const arrow = node(this.sortie.node, '出战箭头', 102, 5, 16, 18).addComponent(Graphics);
        polygon(arrow, lobbyOutline, [[-5, 8], [7, 0], [-5, -8]]);

        this.interior = node(this.root, '营地子页面', 0, 0, campWidth, campHeight);
        this.interiorBackground = card(this.interior, 0, 0, campWidth, campHeight, ink, 22);
        this.interiorPaper = card(this.interior, 0, -15, 400, 574, paper, 15);
        const body = this.interiorBody = node(this.interior, '子页面内容', 0, -15, 400, 574);
        this.interiorHeader = node(this.interior, '子页面标题栏', 0, 0, campWidth, 68);
        this.heading = label(this.interiorHeader, '', -117, 0, 144, 32, cream, true);
        this.role = label(this.interiorHeader, '', 14, 0, 106, 15, mint, true);
        this.reload = button(this.interiorHeader, '刷新', 149, 0, 82, 37, actions.refresh, teal, cream);
        this.retryGM = button(this.interiorHeader, '重试', 149, 0, 82, 37, actions.retryGM, teal, cream);

        this.storage = node(body, '背包内容', 0, 15, 396, 558);
        const stats = this.expansionStats = card(this.storage, 0, 209, 380, 100, teal);
        const statsIcon = node(stats, '背包图标', -143, 3, 50, 50);
        drawBackpack(statsIcon.addComponent(Graphics));
        this.summary = label(stats, '', 8, 13, 214, 27, cream, true);
        this.subtitle = label(stats, '', 8, -16, 214, 15, mint);
        this.capacityBar = node(stats, '容量进度', 8, -35, 214, 6).addComponent(Graphics);

        this.loadout = card(this.storage, 0, 207, 380, 188, loadoutNavy, 14);
        this.loadout.name = '角色与穿戴';
        const halo = node(this.loadout, '角色背景', 0, 8, 136, 136).addComponent(Graphics);
        circle(halo, 0, 0, 66, loadoutBlue);
        circle(halo, 0, 0, 51, new Color('#3D5C6C'));
        drawCampRanger(this.loadout);
        this.loadoutName = lobbyText(this.loadout, '', 0, -78, 172, 17);
        this.equipmentCards = [
            { slot: 'weapon', name: '武器', x: -126, y: 0 },
            { slot: 'shield', name: '盾牌', x: 126, y: 42 },
            { slot: 'armor', name: '护甲', x: 126, y: -42 },
        ].map(({ slot, name, x, y }) => makeEquipmentCard(this.loadout, slot, name, x, y, () => actions.selectEquipped(slot)));

        this.grid = node(this.storage, '道具网格', 0, 103, gridWidth, 0);
        this.grid.getComponent(UITransform)!.setAnchorPoint(0.5, 1);
        this.gridBackground = this.grid.addComponent(Graphics);
        label(this.grid, '持有道具', -126, -23, 112, 19, ink, true);
        this.inventoryCount = label(this.grid, '', -126, -44, 112, 12, muted);
        this.organize = button(this.grid, '一键整理', 36, -32, 88, 34, actions.organize, teal, cream);
        this.organize.text.fontSize = 14;
        this.expand = button(this.grid, '扩容', 128, -32, 88, 34, actions.expand, gold);
        this.expand.text.fontSize = 14;
        this.slotList = verticalList(this.grid, '道具列表', slotListTop, listWidth, 0);
        // 在滚动容器之前判断手势，拖动道具时拦截滚动。
        this.grid.on(Node.EventType.TOUCH_START, this.startSlotGesture, this, true);
        this.grid.on(Node.EventType.TOUCH_MOVE, this.moveSlotGesture, this, true);
        this.grid.on(Node.EventType.TOUCH_END, this.endSlotGesture, this, true);
        this.grid.on(Node.EventType.TOUCH_CANCEL, this.cancelSlotGesture, this, true);

        this.costs = node(this.storage, '扩容材料', 0, 0, 380, 300);
        label(this.costs, '扩容材料', -116, 132, 126, 20, ink, true);
        label(this.costs, '持有 / 需要', 125, 132, 100, 14, muted);
        this.costList = verticalList(this.costs, '扩容材料列表');

        this.detailCard = card(this.storage, 0, 0, 368, 116, lobbyOutline, 10);
        this.detailCard.name = '物品详情';
        this.detailCard.active = false;
        rect(this.detailCard.getComponent(Graphics)!, -182, -56, 364, 112, paper, 8);
        this.detailCard.addComponent(BlockInputEvents);
        this.slotList.scroll.node.on(ScrollView.EventType.SCROLLING, this.positionItemDetail, this);
        const iconFrame = card(this.detailCard, -152, 30, 42, 42, cream, 7);
        this.detailIcon = node(iconFrame, '道具图标', 0, 0, 32, 32).addComponent(Graphics);
        this.detailName = label(this.detailCard, '', 3, 39, 254, 19, ink, true);
        this.detailMeta = label(this.detailCard, '', 3, 20, 254, 13, muted);
        const closeDetail = button(this.detailCard, '×', 151, 34, 38, 38, () => actions.select(), cream);
        closeDetail.control.node.name = '关闭物品详情';
        this.detailDescription = label(this.detailCard, '', 0, 2, 340, 14, ink);
        this.detailAttributes = label(this.detailCard, '', 0, -15, 340, 14, teal, true);
        for (const text of [this.detailName, this.detailMeta, this.detailDescription, this.detailAttributes]) {
            text.horizontalAlign = Label.HorizontalAlign.LEFT;
        }
        this.equip = button(this.detailCard, '穿戴', -125, -38, 94, 34, actions.equip, gold);
        this.unequip = button(this.detailCard, '卸下', -125, -38, 94, 34, actions.unequip, cream);
        this.upgrade = button(this.detailCard, '强化', -7, -38, 132, 34, actions.upgrade, teal, cream);
        this.merge = button(this.detailCard, '合成', 121, -38, 108, 34, actions.merge, rust, cream);
        this.upgrade.text.fontSize = this.merge.text.fontSize = 13;
        for (const view of [this.upgrade, this.merge]) {
            view.text.enableWrapText = true;
            view.text.lineHeight = 14;
            view.text.node.getComponent(UITransform)!.height = 32;
        }
        this.status = label(this.storage, '', 0, -289, 360, 13, rust, true);
        this.confirm = button(this.storage, '确认扩容', 0, -264, 320, 42, actions.expand, gold);

        this.gm = new GMView(body, gmModules, actions.executeGM);
        this.shop = lobbyPlaceholder(body, '商店内容', 'shop', '商店暂未开放');
        this.evolution = node(body, '角色天赋', 0, 0, 372, 540);
        const talentHeader = card(this.evolution, 0, 215, 372, 80, teal, 14);
        const talentPoints = label(talentHeader, '', -51, 11, 246, 25, cream, true);
        label(talentHeader, '每首通一章获得 1 点', -51, -16, 244, 15, mint);
        this.talentList = {
            points: talentPoints,
            status: label(this.evolution, '', 0, -165, 346, 16, rust),
            refresh: button(talentHeader, '刷新', 129, 0, 76, 38, actions.reloadTalents, cream, ink),
            rows: Array.from({ length: 3 }, (_, index) => {
                const row = card(this.evolution, 0, 124 - index * 88, 372, 74, cream, 12);
                const name = label(row, '', -55, 13, 224, 21, ink, true);
                const description = label(row, '', -55, -14, 224, 15, muted);
                const action = button(row, '点亮', 129, 0, 76, 39, () => {
                    const talent = this.talents?.nodes[index];
                    if (talent) actions.talent(talent.id);
                }, gold, ink);
                return { name, description, action };
            }),
        };
        this.challenge = card(body, 0, 152, 372, 202, cream, 16);
        const challengeBadge = card(this.challenge, -121, 43, 76, 76, lobbyPurple, 17);
        lobbyIcon(challengeBadge, 'coop', 0, 0);
        label(this.challenge, '双人合作', 35, 57, 202, 26, ink, true);
        label(this.challenge, '与队友一起抵御怪潮', 35, 26, 228, 16, muted);
        this.openCoop = button(this.challenge, '进入房间大厅', 0, -54, 320, 49, actions.coop, gold).control;
        const challenges = card(this.challenge, 0, -246, 372, 258, cream, 16);
        this.challengeList = {
            title: label(challenges, '章节高难挑战', -38, 98, 264, 18, ink, true),
            status: label(challenges, '', 0, -105, 190, 14, rust),
            refresh: button(challenges, '刷新', 130, 98, 76, 36, actions.refreshCampaign, teal, cream),
            rows: Array.from({ length: CampView.challengesPerPage }, (_, index) => button(challenges, '', 0, 45 - index * 45,
                320, 40, () => {
                    const stage = this.challenges[this.challengePage * CampView.challengesPerPage + index];
                    if (stage) actions.challenge(stage.id);
                }, teal, cream)),
            pages: ([-1, 1] as const).map(direction => button(challenges, direction < 0 ? '上一页' : '下一页',
                direction * 126, -102, 76, 28, () => {
                    this.challengePage += direction;
                    this.renderChallengePage();
                }, teal, cream)),
        };

        const nav = this.nav = card(this.root, 0, -330, 410, 66, lobbyOutline, 14);
        card(nav, 0, 2, 402, 58, lobbyPurple, 11);
        this.tabs = {
            shop: lobbyTab(nav, '商店', 'shop', -160, () => actions.section('shop')),
            backpack: lobbyTab(nav, '背包', 'backpack', -80, actions.backpack),
            home: lobbyTab(nav, '战斗', 'battle', 0, actions.home),
            challenge: lobbyTab(nav, '挑战', 'challenge', 80, () => actions.section('challenge')),
            evolution: lobbyTab(nav, '进化', 'evolution', 160, () => actions.section('evolution')),
        };
        this.dragPreview = makeSlot(this.root, 0);
        this.dragPreview.child.name = '拖动中的道具';
        paintBagTile(this.dragPreview.frame, slotSize, slotSize, true, 0, true);
        this.dragPreview.child.active = false;
    }

    layout(height: number): void {
        const extra = Math.max(0, height - campHeight);
        const inset = extra / 2;
        const backgroundScale = 1 + extra / campHeight;
        this.homeBackground.setScale(1, backgroundScale, 1);
        this.interiorBackground.setScale(1, backgroundScale, 1);
        this.interiorPaper.setScale(1, 1 + extra / 574, 1);
        this.profile.setPosition(0, 319 + inset);
        this.interiorHeader.setPosition(0, 325 + inset);
        this.interiorBody.setPosition(0, -15 + inset);
        this.chapterLayout.setPosition(0, inset * 0.55);
        this.battleControls.setPosition(0, -inset * 0.7);
        this.nav.setPosition(0, -330 - inset);
        if (this.screen === 'backpack') this.layoutBackpack();
    }

    private layoutBackpack(entering = false): void {
        const navTop = this.nav.position.y + this.nav.getComponent(UITransform)!.height / 2;
        const gridTop = this.interiorBody.position.y + this.storage.position.y + this.grid.position.y;
        const gridHeight = gridTop - navTop - gridNavGap;
        const gridSize = this.grid.getComponent(UITransform)!;
        if (gridSize.height !== gridHeight) {
            gridSize.height = gridHeight;
            this.gridBackground.clear();
            rect(this.gridBackground, -gridWidth / 2, -gridHeight, gridWidth, gridHeight, cream, 14);
        }

        const statusHeight = this.status.node.getComponent(UITransform)!.height;
        const gridBottom = this.grid.position.y - gridHeight;
        this.status.node.setPosition(0, gridBottom + statusHeight / 2);
        const footerHeight = this.status.string ? statusHeight : 0;
        const availableHeight = gridHeight + slotListTop - gridPadding;
        const height = availableHeight - footerHeight;

        // 格数较少时优先增加一行，让高屏上的格子仍接近方形。
        const regularRows = Math.ceil(this.slotCapacity / slotColumns);
        const roomyRows = Math.ceil(this.slotCapacity / roomySlotColumns);
        const useRoomySlots = regularRows > 0 && availableHeight > regularRows * maxFiveColumnPitch
            && availableHeight >= roomyRows * slotRowHeight;
        const columns = useRoomySlots ? roomySlotColumns : slotColumns;
        const rows = useRoomySlots ? roomyRows : regularRows;
        const pitch = rows ? Math.max(slotRowHeight, height / rows) : slotRowHeight;
        const contentHeight = rows * pitch;
        const viewport = this.slotList.scroll.node.getComponent(UITransform)!;
        const columnsChanged = columns !== this.displayedSlotColumns;
        if (entering || viewport.height !== height || this.slotList.size.height !== contentHeight || this.slotPitch !== pitch || columnsChanged) {
            const scroll = this.slotList.scroll;
            const previousOffset = scroll.getScrollOffset().y;
            const previousRow = previousOffset / this.slotPitch;
            const firstVisibleSlot = Math.floor(previousRow) * this.displayedSlotColumns;
            const visibleRow = columnsChanged ? Math.floor(firstVisibleSlot / columns) : previousRow;
            let offset = entering ? 0 : visibleRow * pitch;
            if (this.selectedBagSlot !== undefined) {
                const rowTop = Math.floor((this.selectedBagSlot - 1) / columns) * pitch;
                offset = Math.min(rowTop, Math.max(offset, rowTop + pitch - height));
            }
            scroll.stopAutoScroll();
            viewport.height = height;
            viewport.node.setPosition(0, slotListTop - height / 2);
            this.slotList.size.height = contentHeight;
            scroll.scrollToOffset(new Vec2(0, Math.max(0, Math.min(offset, contentHeight - height))));
            this.slotPitch = pitch;
            this.displayedSlotColumns = columns;
        }

        const tileGap = slotRowHeight - slotSize;
        const columnPitch = slotColumns * slotRowHeight / columns;
        const tileWidth = columnPitch - tileGap;
        const tileHeight = pitch - tileGap;
        for (let index = 0; index < this.slotCapacity; index++) {
            const cell = this.slots[index];
            const slot = this.occupiedSlots.get(index + 1);
            const x = (index % columns - (columns - 1) / 2) * columnPitch;
            const y = -(Math.floor(index / columns) + 0.5) * pitch;
            cell.child.setPosition(x, y);
            cell.child.getComponent(UITransform)!.setContentSize(tileWidth, tileHeight);
            cell.quantity.node.setPosition((tileWidth - slotSize) / 2, 11 - tileHeight / 2);
            paintBagTile(cell.frame, tileWidth, tileHeight, !!slot, slot?.growth?.quality, this.selectedBagSlot === index + 1);
        }
        this.positionItemDetail();
    }

    private positionItemDetail(): void {
        const anchor = this.detailAnchor;
        if (this.screen !== 'backpack' || !anchor) {
            this.detailCard.active = false;
            return;
        }

        const storage = this.storage.getComponent(UITransform)!;
        const point = storage.convertToNodeSpaceAR(anchor.worldPosition);
        const anchorHalfHeight = anchor.getComponent(UITransform)!.height / 2;
        let top = point.y + anchorHalfHeight;
        let bottom = point.y - anchorHalfHeight;
        if (this.selectedBagSlot !== undefined) {
            const viewport = this.slotList.scroll.node.getComponent(UITransform)!;
            const viewportY = storage.convertToNodeSpaceAR(viewport.node.worldPosition).y;
            top = Math.min(top, viewportY + viewport.height / 2);
            bottom = Math.max(bottom, viewportY - viewport.height / 2);
            if (top <= bottom) {
                this.detailCard.active = false;
                return;
            }
        }

        const gap = 8;
        const { width, height } = this.detailCard.getComponent(UITransform)!;
        const storageY = this.interiorBody.position.y + this.storage.position.y;
        const headerBottom = this.interiorHeader.position.y - this.interiorHeader.getComponent(UITransform)!.height / 2;
        const navTop = this.nav.position.y + this.nav.getComponent(UITransform)!.height / 2;
        const statusHeight = this.status.string ? this.status.node.getComponent(UITransform)!.height : 0;
        const minY = navTop - storageY + gridNavGap + statusHeight + height / 2;
        const maxY = headerBottom - storageY - gap - height / 2;
        const below = bottom - gap - height / 2;
        const above = top + gap + height / 2;
        const y = Math.min(maxY, Math.max(minY, below >= minY ? below : above));
        const maxX = (campWidth - width) / 2 - gap;
        this.detailCard.setPosition(Math.min(maxX, Math.max(-maxX, point.x)), y);
        this.detailCard.active = true;
    }

    resetGM(): void {
        this.gm.reset();
    }

    private addChapterLights(art: Node, id: number): void {
        const layout = chapterLightLayouts[id];
        if (!layout) return;
        const { width, height } = art.getComponent(UITransform)!;
        const scaleX = width / 800;
        const scaleY = height / 533;
        const { frame, material } = glowResources();
        for (const light of layout) {
            const anchor = node(art, light.name, light.x * scaleX - width / 2, height / 2 - light.y * scaleY,
                light.width * scaleX, light.height * scaleY);
            anchor.angle = light.angle ?? 0;
            const sprite = anchor.addComponent(Sprite);
            sprite.sizeMode = Sprite.SizeMode.CUSTOM;
            if (light.beam) anchor.getComponent(UITransform)!.setAnchorPoint(0, 0.5);
            sprite.spriteFrame = light.beam ? beamFrame() : frame;
            sprite.customMaterial = material;
            const color = new Color(light.tint);
            color.a = 0;
            sprite.color = color;
            this.chapterLights.push({ sprite, light, color });
        }
    }

    update(dt: number): void {
        if (!this.home.activeInHierarchy) return;
        if (this.nameHold) {
            this.nameHold.elapsed += dt;
            if (this.nameHold.elapsed >= 0.8) {
                this.nameHold = undefined;
                this.actions.gm();
                return;
            }
        }
        this.chapterLightTime += dt;
        for (const { sprite, light, color } of this.chapterLights) {
            if (!sprite.node.activeInHierarchy) continue;
            const cycle = (this.chapterLightTime / light.period + light.phase) * Math.PI * 2;
            const pulse = (1 - Math.cos(cycle)) / 2;
            const brightness = light.sweep ? 0.72 + 0.28 * pulse : Math.min(1, Math.max(0, 2 * pulse - 0.55));
            color.a = Math.round(255 * light.intensity * brightness);
            sprite.color = color;
            if (light.sweep) sprite.node.angle = (light.angle ?? 0) + Math.sin(cycle) * light.sweep;
        }
    }

    private renderChallengePage(message = '', busy = false): void {
        const pages = Math.ceil(this.challenges.length / CampView.challengesPerPage);
        this.challengePage = Math.max(0, Math.min(this.challengePage, pages - 1));
        this.challengeList.status.string = message || (pages > 1 ? `${this.challengePage + 1} / ${pages}` : '');
        this.challengeList.refresh.control.interactable = !busy;
        this.challengeList.pages.forEach((button, index) => {
            button.control.node.active = !message && pages > 1;
            button.control.interactable = !busy && (index === 0 ? this.challengePage > 0 : this.challengePage + 1 < pages);
        });
        this.challengeList.rows.forEach((row, index) => {
            const stage = this.challenges[this.challengePage * CampView.challengesPerPage + index];
            row.control.node.active = !!stage;
            row.control.interactable = !busy;
            row.text.string = stage ? `第 ${stage.id} 关 · ${stage.name}` : '';
        });
    }

    private renderChapter(state: CampState, entering: boolean): void {
        const { chapter, chapterIndex, chapterCount, chapterCleared, chapterUnlocked, campaignReady, campaignMessage, busy } = state;
        if (entering || chapterIndex !== this.chapterIndex) {
            Tween.stopAllByTarget(this.chapterPage);
            const slide = !entering && this.chapterIndex >= 0 && chapterIndex >= 0;
            this.chapterPage.setPosition(slide ? Math.sign(chapterIndex - this.chapterIndex) * 110 : 0, 0);
            if (slide) tween(this.chapterPage).to(0.2, { position: new Vec3() }, { easing: 'quadOut' }).start();
            this.chapterIndex = chapterIndex;
        }
        const art = this.chapterMaps.get(chapter?.id ?? 0) ?? this.chapterMaps.get(0);
        for (const map of this.chapterMaps.values()) map.active = map === art;
        this.chapterBadge.node.parent!.active = !!chapter;
        this.chapterBadge.string = chapter ? `第 ${chapter.id} 关` : '';
        this.chapterName.string = chapter?.name ?? '主线关卡';
        this.chapterState.node.parent!.active = !!chapter;
        this.chapterState.string = chapterCleared ? '已通关' :
            chapterUnlocked ? `怪潮 ${chapter?.duration} 秒` : campaignReady ? '尚未解锁' : '进度待同步';
        this.chapterCanSwipe = !busy && chapterCount > 1;
        if (!this.chapterCanSwipe) this.chapterTouch = undefined;
        this.chapterArrows[0].node.active = chapterIndex > 0;
        this.chapterArrows[1].node.active = chapterIndex >= 0 && chapterIndex + 1 < chapterCount;
        for (const arrow of this.chapterArrows) arrow.interactable = this.chapterCanSwipe;
        const repeat = chapter?.repeatRewards?.map(({ name, quantity }) => `${name} ×${quantity}`).join('  ');
        this.campaignStatus.string = campaignMessage || (chapterCleared && repeat ? `重玩收益 · ${repeat}` : '');
        this.sortie.interactable = !busy && (chapterUnlocked || !campaignReady);
        this.sortieOpacity.opacity = campaignReady && !chapterUnlocked ? 180 : 255;
        this.sortieText.string = busy ? '请稍候…' : !campaignReady ? '刷新进度' :
            chapterCleared ? '再次出战' : chapterUnlocked ? '主线出战' : '尚未解锁';
    }

    private chapterPoint(event: EventTouch): Vec2 {
        const { x, y } = event.getUILocation();
        const area = event.currentTarget as Node;
        const local = area.getComponent(UITransform)!.convertToNodeSpaceAR(new Vec3(x, y, 0));
        return new Vec2(local.x, local.y);
    }

    private beginChapterSwipe(event: EventTouch): void {
        const id = event.getID();
        if (id !== null && this.chapterCanSwipe && !this.chapterTouch) {
            this.chapterTouch = { id, origin: this.chapterPoint(event) };
        }
    }

    private trackChapterSwipe(event: EventTouch): void {
        const touch = this.chapterTouch;
        if (!touch || event.getID() !== touch.id) return;
        const delta = this.chapterPoint(event).subtract(touch.origin);
        if (Math.abs(delta.x) >= 42 && Math.abs(delta.x) > Math.abs(delta.y)) {
            this.chapterTouch = undefined;
            playSound('click');
            this.actions.switchCampaignStage(delta.x < 0 ? 1 : -1);
        }
    }

    private endChapterSwipe(event: EventTouch): void {
        this.trackChapterSwipe(event);
        this.cancelChapterSwipe(event);
    }

    private cancelChapterSwipe(event: EventTouch): void {
        if (event.getID() === this.chapterTouch?.id) this.chapterTouch = undefined;
    }

    render(state: CampState): void {
        const { screen, backpack, materials, busy } = state;
        const entering = screen !== this.screen;
        this.screen = screen;
        this.canDrag = screen === 'backpack' && !busy;
        if (entering || !this.canDrag) {
            this.clearSlotGesture();
        }
        const atHome = screen === 'home';
        const atGM = screen === 'gm';
        const expanding = screen === 'expand';
        const atStorage = screen === 'backpack' || expanding;
        const selectedTab = atGM || atHome ? 'home' : expanding ? 'backpack' : screen;
        this.canOpenGM = atHome && !busy;
        if (!this.canOpenGM) this.nameHold = undefined;
        if (!atHome) this.chapterTouch = undefined;
        this.home.active = atHome;
        this.interior.active = !atHome;
        this.storage.active = atStorage;
        this.shop.active = screen === 'shop';
        this.challenge.active = screen === 'challenge';
        this.evolution.active = screen === 'evolution';
        this.gm.root.active = atGM;
        this.tabs.backpack.text.string = expanding ? '返回背包' : '背包';
        this.heading.string = atGM ? 'GM' : expanding ? '背包扩容' : this.tabs[selectedTab].text.string;
        this.role.node.active = atGM || expanding;
        this.role.string = state.roleName;
        this.portraitName.string = state.roleName;
        this.coop.interactable = !busy;
        this.openCoop.interactable = !busy;
        this.reload.control.node.active = atStorage;
        this.reload.control.interactable = !busy;
        this.retryGM.control.node.active = atGM && state.gmPending;
        this.retryGM.control.interactable = !busy;
        for (const [section, tab] of Object.entries(this.tabs)) {
            tab.control.interactable = !busy && section !== screen;
            tab.selected.active = section === selectedTab;
            tab.text.color = tab.selected.active ? lobbyGold : lobbyWhite;
        }
        if (atGM) {
            this.gm.render(busy, state.gmPending, state.message);
            return;
        }
        if (atHome) {
            this.renderChapter(state, entering);
            return;
        }
        if (screen === 'challenge') {
            this.challenges = state.challenges;
            this.challengeList.title.string = state.challenges.length ? '章节高难挑战 · 重打收益翻倍' : '章节高难挑战';
            this.renderChallengePage(state.campaignMessage || (state.campaignReady && !state.challenges.length ? '首次通关后解锁对应挑战' : ''), busy);
            return;
        }
        if (screen === 'evolution') {
            this.talents = state.talents;
            const points = state.talents?.availablePoints;
            this.talentList.points.string = points === undefined ? (busy ? '正在读取天赋…' : '角色天赋') : `可分配 ${points} 点`;
            this.talentList.status.string = state.message;
            this.talentList.refresh.control.interactable = !busy;
            this.talentList.rows.forEach((row, index) => {
                const talent = state.talents?.nodes[index];
                row.name.node.parent!.active = !!talent;
                if (!talent) return;
                row.name.string = `${talent.name} · ${talent.rank}/${talent.maxRank}`;
                row.description.string = talent.description;
                row.action.text.string = talent.rank >= talent.maxRank ? '已满级' : points ? '点亮' : '点数不足';
                row.action.control.interactable = !busy && (points ?? 0) > 0 && talent.rank < talent.maxRank;
            });
            return;
        }
        if (!atStorage) return;

        const capacity = backpack?.capacity ?? 0;
        const used = backpack?.slots.length ?? 0;
        const expansion = backpack?.nextExpansion;
        this.summary.string = backpack
            ? expanding && expansion ? `${capacity} → ${capacity + expansion.extraSlots} 格` : `${used} / ${capacity} 格`
            : busy ? '读取中…' : '背包读取失败';
        this.subtitle.string = backpack
            ? expanding ? '扩容前后容量' : `已用容量  ·  扩容等级 ${backpack.expansionLevel}`
            : '可点击右上角刷新';
        this.capacityBar.clear();
        rect(this.capacityBar, -107, -3, 214, 6, ink, 3);
        if (used > 0 && capacity > 0) {
            rect(this.capacityBar, -107, -3, Math.max(6, 214 * Math.min(1, used / capacity)), 6, gold, 3);
        }

        this.grid.active = !expanding;
        this.loadout.active = !expanding;
        this.expansionStats.active = expanding;
        this.costs.active = expanding;
        this.status.string = state.message;
        if (expanding) this.status.node.setPosition(0, -228);
        this.expand.control.interactable = !busy && !!expansion;
        this.expand.control.node.active = !!backpack;
        this.expand.text.string = expansion ? `扩容 +${expansion.extraSlots}` : '扩容已满';
        this.expand.text.color = expansion ? ink : muted;

        const selectedItem = backpack?.slots.find(({ slot }) => slot === state.selectedSlot);
        const selectedEquipment = state.equipment.find(item => item.equipmentSlot === state.selectedEquipmentSlot);
        if (expanding) this.detailCard.active = false;

        const itemName = (id: number) => backpack?.itemNames[id] || `道具 ${id}`;
        this.confirm.control.node.active = expanding;
        if (expanding) {
            const affordable = materials.every(({ owned, required }) => owned >= required);
            this.confirm.control.interactable = !busy && !!expansion && affordable;
            this.confirm.text.string = busy ? '处理中…' : affordable ? '确认扩容' : '材料不足';
            this.confirm.text.color = affordable ? ink : rust;
            for (let index = this.materialRows.length; index < materials.length; index++) {
                this.materialRows.push(makeMaterialRow(this.costList.content, index));
            }
            resizeList(this.costList, materials.length * costRowHeight, entering);
            this.materialRows.forEach((row, index) => {
                const cost = materials[index];
                row.box.active = !!cost;
                if (cost) {
                    row.name.string = itemName(cost.id);
                    row.amount.string = `${cost.owned} / ${cost.required}`;
                    row.amount.color = cost.owned >= cost.required ? teal : rust;
                    drawItem(row.icon, cost.id);
                }
            });
            return;
        }

        this.loadoutName.string = state.roleName;
        this.inventoryCount.string = backpack ? `${used} / ${capacity} 格 · Lv.${backpack.expansionLevel}` : this.summary.string;
        for (const { slot, name, control, frame, icon, caption } of this.equipmentCards) {
            const item = state.equipment.find(equipped => equipped.equipmentSlot === slot);
            control.interactable = !busy && !!backpack && !!item;
            paintBagTile(frame, 86, 69, !!item, item?.growth?.quality, !!item && item === selectedEquipment);
            drawItem(icon, item?.itemId);
            caption.string = item ? `${name} · Lv.${item.growth?.level ?? 1}` : name;
        }

        this.occupiedSlots = new Map(backpack?.slots.map((slot) => [slot.slot, slot]));
        this.slotCapacity = capacity;
        this.selectedBagSlot = selectedItem?.slot;
        this.organize.control.interactable = !busy && used > 0;
        for (let index = this.slots.length; index < capacity; index++) {
            this.slots.push(makeSlot(this.slotList.content, index));
        }
        this.slots.forEach((cell, index) => {
            const number = index + 1;
            const slot = this.occupiedSlots.get(number);
            cell.child.active = number <= capacity;
            if (!cell.child.active) return;
            drawItem(cell.icon, slot?.itemId);
            cell.quantity.string = slot?.growth ? `Lv.${slot.growth.level}` : slot ? `×${slot.quantity}` : '';
        });
        this.detailAnchor = selectedItem ? this.slots[selectedItem.slot - 1]?.child
            : this.equipmentCards.find(({ slot }) => slot === selectedEquipment?.equipmentSlot)?.control.node;
        if (this.detailAnchor) this.renderItemDetail(backpack, selectedItem, selectedEquipment, busy);
        this.layoutBackpack(entering);
    }

    private renderItemDetail(backpack: BackpackState | undefined, item: BackpackSlot | undefined,
        equipped: EquippedItem | undefined, busy: boolean): void {
        const selected = item ?? equipped;
        const growth = selected?.growth;
        this.detailIcon.node.parent!.active = !!selected;
        this.equip.control.node.active = !!item?.equipmentSlot;
        this.equip.control.interactable = !busy;
        this.unequip.control.node.active = !!equipped;
        this.unequip.control.interactable = !busy;
        this.upgrade.control.node.active = this.merge.control.node.active = !!growth?.levelCap;
        const detail = item ? backpack?.itemDetails?.[item.itemId] : equipped?.detail;
        const part = selected?.equipmentSlot ? equipmentNames[selected.equipmentSlot] ?? '装备' : '';
        this.detailName.string = item ? backpack?.itemNames[item.itemId] || `道具 ${item.itemId}` : equipped?.name ?? '';
        this.detailName.color = qualityColors[growth?.quality ?? 0] ?? ink;
        this.detailMeta.string = growth
            ? [part, qualityNames[growth.quality], growth.levelCap ? `Lv.${growth.level}/${growth.levelCap}` : `Lv.${growth.level}`, equipped ? '已穿戴' : ''].filter(Boolean).join(' · ')
            : item ? [part || detail?.category, `数量 ×${item.quantity}`].filter(Boolean).join(' · ') : part;
        this.detailDescription.string = growth?.trait || detail?.description || '';
        this.detailAttributes.string = (growth?.attributes ?? detail?.attributes)?.map(({ name, value, unit }) => {
            const sign = value > 0 ? '+' : '';
            return `${name} ${sign}${value}${unit === '点' ? '' : unit}`;
        }).join(' · ') ?? '';
        if (selected) drawItem(this.detailIcon, selected.itemId);
        if (!growth) return;

        const costs = Object.entries(growth.upgradeCosts);
        const affordable = costs.every(([id, required]) => (backpack?.slots ?? [])
            .reduce((total, slot) => total + (slot.itemId === Number(id) ? slot.quantity : 0), 0) >= required);
        const costText = costs.map(([id, amount]) => id === '1002' ? `${amount}金币`
            : id === '1009' ? `${amount}零件` : `${amount}${backpack?.itemNames[Number(id)] ?? '材料'}`).join(' + ');
        this.upgrade.text.string = costs.length ? `强化\n${costText}` : '强化已满级';
        this.upgrade.control.interactable = !busy && costs.length > 0 && affordable;
        this.upgrade.text.color = this.upgrade.control.interactable ? cream : mint;
        this.merge.text.string = growth.mergeRequired
            ? `合成 ${growth.mergeAvailable}/${growth.mergeRequired}\n同款普通 Lv.1` : '已达最高品质';
        this.merge.control.interactable = !busy && growth.mergeRequired > 0 && growth.mergeAvailable >= growth.mergeRequired;
        this.merge.text.color = this.merge.control.interactable ? cream : paper;
    }

    private slotAt(event: EventTouch): number {
        const point = event.getLocation();
        const viewport = this.slotList.scroll.node.getComponent(UITransform)!;
        if (!viewport.hitTest(point, event.windowId)) {
            return 0;
        }
        return this.slots.findIndex(({ child }) =>
            child.active && child.getComponent(UITransform)!.hitTest(point, event.windowId)) + 1;
    }

    private startSlotGesture(event: EventTouch): void {
        const id = event.getID();
        if (!this.canDrag || this.gesture || id === null) {
            return;
        }
        const slot = this.slotAt(event);
        if (slot) {
            this.gesture = { id, slot, item: this.occupiedSlots.get(slot), start: event.getUILocation(), startedAt: performance.now() };
        }
    }

    private moveSlotGesture(event: EventTouch): void {
        const gesture = this.gesture;
        if (!gesture || event.getID() !== gesture.id) {
            return;
        }
        const point = event.getUILocation();
        if (!this.dragPreview.child.active) {
            const dx = Math.abs(point.x - gesture.start.x);
            const dy = Math.abs(point.y - gesture.start.y);
            if (Math.max(dx, dy) < 8) {
                if (gesture.item) event.propagationStopped = true;
                return;
            }
            const canScroll = this.slotList.size.height > this.slotList.scroll.node.getComponent(UITransform)!.height;
            if (!gesture.item || (canScroll && dy > dx && performance.now() - gesture.startedAt < 250)) {
                this.clearSlotGesture();
                return;
            }
            drawItem(this.dragPreview.icon, gesture.item.itemId);
            this.dragPreview.quantity.string = gesture.item.growth ? `Lv.${gesture.item.growth.level}` : `×${gesture.item.quantity}`;
            this.dragPreview.child.active = true;
        }
        this.dragPreview.child.setWorldPosition(new Vec3(point.x, point.y, 0));
        event.propagationStopped = true;
    }

    private endSlotGesture(event: EventTouch): void {
        const gesture = this.gesture;
        if (!gesture || event.getID() !== gesture.id) {
            return;
        }
        const dragging = this.dragPreview.child.active;
        const target = this.slotAt(event);
        this.clearSlotGesture();
        if (dragging && target && target !== gesture.slot) {
            playSound('click');
            this.actions.move(gesture.slot, target);
        } else if (!dragging && target === gesture.slot) {
            if (gesture.item) playSound('click');
            this.actions.select(gesture.item ? target : undefined);
        }
    }

    private cancelSlotGesture(event: EventTouch): void {
        if (this.gesture && event.getID() === this.gesture.id) {
            this.clearSlotGesture();
        }
    }

    private clearSlotGesture(): void {
        this.gesture = undefined;
        this.dragPreview.child.active = false;
    }
}
