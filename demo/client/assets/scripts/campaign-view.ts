import { BattleSounds } from './battle-sounds';
import { playSound } from './game-audio';
import { BlockInputEvents, Color, EventKeyboard, EventTouch, Graphics, Input, KeyCode, Label, Mask, Node, UITransform, Vec3, input, game, Game, sys } from 'cc';
import { arenaHeight, arenaWidth, Battle } from './campaign-battle';
import { CoopCampaign, packMovement } from './coop-campaign';
import type { Chapter } from './campaign-battle';
import type { CampaignBattleSetup } from './generated/campaign_pb';
import { arc, CampaignEffects, fxColors, line, ring, tint } from './campaign-effects';
import { campaignTerrain, drawCampaignTerrain } from './campaign-terrain';
import { CampaignLighting } from './campaign-lighting';
import { drawMonster, drawRanger } from './campaign-actors';
import { button, campHeight, campWidth, card, circle, label, node, rect } from './camp-view';

const ink = new Color('#172730');
const teal = new Color('#253F40');
const mint = new Color('#C2D6BC');
const cream = new Color('#FFFAEC');
const gold = new Color('#FFBF52');
const muted = new Color('#94AAA2');
const ground = new Color('#263939');
const stageFloors = [ground, new Color('#25333E'), new Color('#323044')];
const grid = new Color('#2E4543');
const shadow = new Color('#122022');
const health = new Color('#ED7760');
const crystalColor = new Color('#69E8D0');
const coopNight = new Color('#21152F');
const coopPanel = new Color('#352745');
const coopBorder = new Color('#614A76');
const coopExperience = new Color('#B695F5');
const activeNames = [
    ['chain', '闪电'], ['frost', '冰爆'], ['orbit', '旋刃'], ['aura', '脉冲'],
    ['meteor', '陨火'], ['split', '副炮'], ['shield', '护盾'],
    ['rail', '光束'], ['fire', '烈焰'], ['returnBlade', '飞刃'],
] as const;
const skillColors = {
    chain: fxColors.chain, frost: fxColors.frost, orbit: fxColors.orbit,
    aura: fxColors.aura, meteor: fxColors.meteor, split: gold, shield: fxColors.shield,
    rail: fxColors.rail, fire: fxColors.fire, returnBlade: fxColors.returnBlade,
};
const supplyNames = { chest: '精英宝箱', magnet: '经验磁铁', bomb: '战场炸弹', heal: '急救补给' } as const;
const joystickBase = new Color('#BCC8A553');
const stageColors = [new Color('#647C5B'), new Color('#5D777C'), new Color('#806D82')];
const joystickKnob = new Color('#E8ECCD9C');
const shade = new Color('#101A1ADA');
const stepTime = 1 / 60;
const maxArenaZoom = 1.5;

type Actions = {
    start: (chapter: Chapter) => void;
    leave: () => void;
    clear: (chapter: Chapter) => void;
};

function coopHealthCard(parent: Node, name: string, x: number, accent: Color) {
    const frame = card(parent, x, 0, 190, 42, coopBorder, 8);
    card(frame, 0, 0, 188, 40, coopPanel, 7);
    const caption = label(frame, name, -48, 7, 74, 15, accent, true);
    caption.horizontalAlign = Label.HorizontalAlign.LEFT;
    const value = label(frame, '', 29, 7, 114, 15, cream, true);
    value.horizontalAlign = Label.HorizontalAlign.RIGHT;
    const bar = node(frame, '生命条', 0, -11, 170, 6).addComponent(Graphics);
    return { value, bar, accent };
}

function renderCoopHealth(card: ReturnType<typeof coopHealthCard>, hp: number, maxHP: number): void {
    card.value.string = hp > 0 ? `${hp} / ${maxHP}` : '已倒下';
    card.value.color = hp > 0 ? cream : health;
    card.bar.clear();
    rect(card.bar, -85, -3, 170, 6, coopNight, 3);
    if (hp > 0) rect(card.bar, -85, -3, 170 * Math.min(1, hp / maxHP), 6, card.accent, 3);
}

export class CampaignView {
    readonly root: Node;
    private readonly battleSounds = new BattleSounds();
    private readonly screenBackground: Node;
    private readonly coopBackground: Node;
    private readonly run: Node;
    private readonly header: Node;
    private readonly footer: Node;
    private readonly board: Node;
    private readonly viewport: UITransform;
    private readonly viewportGround: Graphics;
    private readonly viewportOverlay: Graphics;
    private readonly world: Node;
    private readonly background: Graphics;
    private readonly actionLayer: Node;
    private readonly groundEffects: Graphics;
    private readonly entities: Graphics;
    private readonly vfx: CampaignEffects;
    private readonly lighting: CampaignLighting;
    private readonly streak: Label;
    private readonly alert: Label;
    private readonly effects: Graphics;
    private readonly title: Label;
    private readonly timer: Label;
    private readonly stats: Label;
    private readonly pauseButton: ReturnType<typeof button>;
    private readonly bars: Graphics;
    private readonly coopHud: {
        root: Node;
        party: Node;
        progress: Node;
        self: ReturnType<typeof coopHealthCard>;
        peer: ReturnType<typeof coopHealthCard>;
        level: Label;
        kills: Label;
        xp: Graphics;
    };
    private readonly coopMarkers: Label[];
    private readonly hint: Label;
    private readonly dialog: Node;
    private readonly dialogShade: Node;
    private readonly dialogTitle: Label;
    private readonly dialogText: Label;
    private readonly dialogButtons: (ReturnType<typeof button> & { detail: Label })[];
    private readonly keys = new Set<KeyCode>();
    private touch?: { id: number; x: number; y: number; dx: number; dy: number };
    private battle?: Battle;
    private coop?: CoopCampaign;
    private slot: 0 | 1 = 0;
    private pendingUpgrade = 0;
    private displayedUpgrade = -1;
    private paused = false;
    private busy = false;
    private elapsed = 0;
    private finishAnimation = 0;
    private resultMessage = '';
    private listening = false;

    get inBattle(): boolean { return !!this.battle; }

    constructor(parent: Node, private readonly actions: Actions) {
        this.root = node(parent, '主线关卡', 0, 0, campWidth, campHeight);
        this.root.active = false;
        this.screenBackground = card(this.root, 0, 0, campWidth, campHeight, ink, 22);
        this.run = node(this.root, '战斗', 0, 0, campWidth, campHeight);
        this.run.active = false;
        this.header = node(this.run, '战斗顶部', 0, 0, campWidth, 0);
        this.footer = node(this.run, '战斗底部', 0, 0, campWidth, 0);
        this.title = label(this.header, '', -95, 329, 195, 23, cream, true);
        this.timer = label(this.header, '', 59, 329, 104, 19, gold, true);
        this.pauseButton = button(this.header, '暂停', 154, 329, 77, 37, () => this.pause(), teal, cream);
        this.bars = node(this.header, '生命和经验', 0, 297, 400, 19).addComponent(Graphics);
        this.stats = label(this.footer, '', 0, -297, 390, 18, cream, true);
        this.hint = label(this.footer, '拖动战场移动  ·  方向键 / WASD', 0, -333, 380, 15, muted);
        const coopHud = node(this.run, '双人战斗信息', 0, 0, campWidth, campHeight);
        coopHud.active = false;
        this.coopBackground = card(coopHud, 0, 0, campWidth, campHeight, coopNight, 22);
        const coopParty = node(coopHud, '队伍生命', 0, 288, 390, 42);
        const coopProgress = node(coopHud, '战斗进度', 0, -290, 390, 24);
        this.coopHud = {
            root: coopHud,
            party: coopParty,
            progress: coopProgress,
            self: coopHealthCard(coopParty, '你', -100, crystalColor),
            peer: coopHealthCard(coopParty, '队友', 100, gold),
            level: label(coopProgress, '', -158, 0, 78, 16, cream, true),
            kills: label(coopProgress, '', 150, 0, 94, 16, cream, true),
            xp: node(coopProgress, '经验条', -4, 0, 214, 6).addComponent(Graphics),
        };
        coopHud.setSiblingIndex(0);
        this.board = node(this.run, '战场', 0, -1, arenaWidth, arenaHeight);
        const arena = node(this.board, '战场可视范围', 0, 0, arenaWidth, arenaHeight);
        this.viewport = arena.getComponent(UITransform)!;
        arena.addComponent(Mask).type = Mask.Type.GRAPHICS_RECT;
        this.viewportGround = node(arena, '战场底色', 0, 0, arenaWidth, arenaHeight).addComponent(Graphics);
        this.world = node(arena, '战场镜头', 0, 0, arenaWidth, arenaHeight);
        const floor = node(this.world, '地面', 0, 0, arenaWidth, arenaHeight);
        this.background = floor.addComponent(Graphics);
        this.actionLayer = node(this.world, '冲击镜头', 0, 0, arenaWidth, arenaHeight);
        this.groundEffects = node(this.actionLayer, '落点预警', 0, 0, arenaWidth, arenaHeight).addComponent(Graphics);
        this.entities = node(this.actionLayer, '战斗单位', 0, 0, arenaWidth, arenaHeight).addComponent(Graphics);
        this.lighting = new CampaignLighting(this.actionLayer);
        this.effects = node(this.actionLayer, '战斗特效', 0, 0, arenaWidth, arenaHeight).addComponent(Graphics);
        this.vfx = new CampaignEffects(this.actionLayer);
        this.viewportOverlay = node(arena, '战场提示与摇杆', 0, 0, arenaWidth, arenaHeight).addComponent(Graphics);
        this.alert = label(arena, '', 0, 215, 370, 23, gold, true);
        this.alert.enableOutline = true;
        this.alert.outlineColor = ink;
        this.alert.outlineWidth = 3;
        this.streak = label(arena, '', 118, 178, 144, 29, gold, true);
        this.streak.enableOutline = true;
        this.streak.outlineColor = new Color('#190B34');
        this.streak.outlineWidth = 4;
        this.coopMarkers = [crystalColor, gold].map((color, index) => {
            const marker = label(arena, index === 0 ? '你' : '队友', 0, 0, 48, 14, color, true);
            marker.enableOutline = true;
            marker.outlineColor = ink;
            marker.outlineWidth = 2;
            marker.node.active = false;
            return marker;
        });
        this.alert.node.setSiblingIndex(arena.children.length - 1);
        this.board.on(Node.EventType.TOUCH_START, this.touchStart, this);
        this.board.on(Node.EventType.TOUCH_MOVE, this.touchMove, this);
        this.board.on(Node.EventType.TOUCH_END, this.touchEnd, this);
        this.board.on(Node.EventType.TOUCH_CANCEL, this.touchEnd, this);

        this.dialog = node(this.run, '战斗弹窗', 0, 0, campWidth, campHeight);
        this.dialogShade = card(this.dialog, 0, 0, campWidth, campHeight, shade, 18);
        this.dialogShade.addComponent(BlockInputEvents);
        const modal = card(this.dialog, 0, 0, 370, 324, teal, 15);
        this.dialogTitle = label(modal, '', 0, 116, 330, 30, cream, true);
        this.dialogText = label(modal, '', 0, 77, 340, 16, mint);
        this.dialogButtons = [28, -38, -104].map((y, i) => {
            const option = button(modal, '', 0, y, 322, 55, () => this.dialogAction(i), i === 0 ? gold : cream);
            const detail = label(option.control.node, '', 0, -9, 306, 12, teal);
            detail.lineHeight = 14;
            detail.node.getComponent(UITransform)!.height = 30;
            return { ...option, detail };
        });
        this.dialog.active = false;
    }

    layout(height: number): void {
        const screenHeight = Math.max(campHeight, height);
        const inset = (screenHeight - campHeight) / 2;
        const backgroundScale = screenHeight / campHeight;
        this.screenBackground.setScale(1, backgroundScale, 1);
        this.coopBackground.setScale(1, backgroundScale, 1);
        this.dialogShade.setScale(1, backgroundScale, 1);
        this.header.setPosition(0, inset);
        this.footer.setPosition(0, -inset);
        this.coopHud.party.setPosition(0, 288 + inset);
        this.coopHud.progress.setPosition(0, -290 - inset);

        const boardHeight = arenaHeight + 2 * inset;
        if (boardHeight === this.viewport.height) return;
        this.board.getComponent(UITransform)!.height = boardHeight;
        this.viewport.height = boardHeight;
        const zoom = Math.min(maxArenaZoom, boardHeight / arenaHeight);
        this.world.setScale(zoom, zoom, 1);
        this.alert.node.setPosition(0, boardHeight / 2 - 50);
        this.streak.node.setPosition(118, boardHeight / 2 - 87);
        this.touch = undefined;
        if (this.battle) {
            this.drawViewportGround(this.battle.chapter);
            this.renderBattle(this.battle.time + this.finishAnimation);
        }
    }

    renderStatus(busy: boolean, message: string): void {
        this.busy = busy;
        if (this.battle?.phase === 'lost' && this.dialog.active && !this.paused) {
            this.dialogText.string = message || `击退 ${this.battle.kills} 个敌人`;
        }
        if (this.dialog.active && (this.battle?.phase === 'lost' || this.battle?.phase === 'won')) {
            this.dialogButtons.forEach(({ control }) => { control.interactable = !busy; });
        }
    }

    start(chapter: Chapter, setup: CampaignBattleSetup): void {
        this.begin(new Battle(chapter, setup));
    }

    startCoop(coop: CoopCampaign, slot: 0 | 1): void {
        this.coop = coop;
        this.slot = slot;
        this.begin(coop.battle);
        if (sys.isBrowser) game.canvas?.focus({ preventScroll: true });
    }

    sampleCoop(): number {
        const [dx, dy] = this.movement();
        return packMovement(dx, dy) | this.pendingUpgrade;
    }

    private begin(battle: Battle): void {
        this.battle = battle;
        this.battleSounds.reset();
        const chapter = battle.chapter;
        this.elapsed = 0;
        this.pendingUpgrade = 0;
        this.displayedUpgrade = -1;
        this.pauseButton.text.string = this.coop ? '退出' : '暂停';
        this.coopHud.root.active = !!this.coop;
        this.bars.node.active = !this.coop;
        this.stats.node.active = !this.coop;
        this.title.node.setPosition(this.coop ? -119 : -95, 329);
        this.title.node.getComponent(UITransform)!.width = this.coop ? 144 : 195;
        this.timer.node.setPosition(this.coop ? 0 : 59, 329);
        for (const marker of this.coopMarkers) marker.node.active = false;
        this.finishAnimation = 0;
        this.resultMessage = '';
        this.paused = false;
        this.run.active = true;
        this.dialog.active = false;
        this.hint.string = '拖动战场移动  ·  方向键 / WASD';
        this.title.string = chapter.name;
        this.drawGround(chapter);
        this.listen(true);
        this.renderBattle();
    }

    reset(): void {
        this.listen(false);
        this.battle = undefined;
        this.coop = undefined;
        this.slot = 0;
        this.pendingUpgrade = 0;
        this.paused = false;
        this.busy = false;
        this.run.active = false;
        this.dialog.active = false;
        this.coopHud.root.active = false;
    }

    update(dt: number): void {
        const battle = this.battle;
        if (!battle || this.paused) return;
        if (battle.phase === 'won' || battle.phase === 'lost') {
            if (this.coop && this.displayedUpgrade !== -1) {
                this.displayedUpgrade = -1;
                this.pendingUpgrade = 0;
                this.dialog.active = false;
            }
            if (this.dialog.active) return;
            this.finishAnimation += Math.min(dt, 0.1);
            this.renderBattle(battle.time + this.finishAnimation);
            if (this.finishAnimation >= 0.52) {
                battle.asPlayer(this.slot, () => this.showDialog());
            }
            return;
        }
        if (this.coop) {
            this.updateCoopView(battle);
            return;
        }
        if (battle.phase !== 'playing') return;
        const [dx, dy] = this.movement();
        this.elapsed += Math.min(dt, 0.1);
        while (this.elapsed >= stepTime && battle.phase === 'playing') {
            battle.step(stepTime, dx, dy);
            this.elapsed -= stepTime;
        }
        this.draw(battle);
        if (battle.phase !== 'playing') {
            this.elapsed = 0;
            this.clearInput();
            if (battle.phase === 'upgrade') this.showDialog();
            else if (battle.phase === 'won') this.actions.clear(battle.chapter);
        }
    }

    private movement(): [number, number] {
        const dx = this.touch?.dx ?? (
            Number(this.pressed(KeyCode.ARROW_RIGHT, KeyCode.KEY_D)) - Number(this.pressed(KeyCode.ARROW_LEFT, KeyCode.KEY_A)));
        const dy = this.touch?.dy ?? (
            Number(this.pressed(KeyCode.ARROW_UP, KeyCode.KEY_W)) - Number(this.pressed(KeyCode.ARROW_DOWN, KeyCode.KEY_S)));
        return [dx, dy];
    }

    private renderBattle(now?: number): void {
        const battle = this.battle;
        if (battle) battle.asPlayer(this.slot, () => this.draw(battle, now));
    }

    private updateCoopView(battle: Battle): void {
        if (battle.phase === 'upgrade') {
            const key = battle.asPlayer(this.slot, () => battle.choices.length ? battle.upgradeToken : 0);
            if (key !== this.displayedUpgrade) {
                this.clearInput();
                this.pendingUpgrade = 0;
                this.displayedUpgrade = key;
                battle.asPlayer(this.slot, () => this.showDialog());
            }
        } else if (this.displayedUpgrade !== -1) {
            this.pendingUpgrade = 0;
            this.displayedUpgrade = -1;
            this.dialog.active = false;
        }
        this.renderBattle();
    }

    settlement(message: string): void {
        if (this.battle?.phase !== 'won') return;
        this.resultMessage = message;
        if (this.dialog.active) this.dialogText.string = message;
    }

    private listen(active: boolean): void {
        if (this.listening === active) return;
        this.listening = active;
        if (active) {
            input.on(Input.EventType.KEY_DOWN, this.keyDown, this);
            input.on(Input.EventType.KEY_UP, this.keyUp, this);
            game.on(Game.EVENT_HIDE, this.clearInput, this);
            if (sys.isBrowser) window.addEventListener('blur', this.clearInput);
        } else {
            input.off(Input.EventType.KEY_DOWN, this.keyDown, this);
            input.off(Input.EventType.KEY_UP, this.keyUp, this);
            game.off(Game.EVENT_HIDE, this.clearInput, this);
            if (sys.isBrowser) window.removeEventListener('blur', this.clearInput);
            this.clearInput();
        }
    }

    private keyDown(event: EventKeyboard): void { this.keys.add(event.keyCode); }
    private keyUp(event: EventKeyboard): void { this.keys.delete(event.keyCode); }
    private pressed(a: KeyCode, b: KeyCode): boolean { return this.keys.has(a) || this.keys.has(b); }
    private readonly clearInput = (): void => {
        this.keys.clear();
        this.touch = undefined;
    };

    private touchStart(event: EventTouch): void {
        const id = event.getID();
        if (id === null || this.touch || this.dialog.active) return;
        const { x, y } = this.localPoint(event);
        this.touch = { id, x, y, dx: 0, dy: 0 };
    }

    private touchMove(event: EventTouch): void {
        if (!this.touch || event.getID() !== this.touch.id) return;
        const { x, y } = this.localPoint(event);
        const dx = x - this.touch.x;
        const dy = y - this.touch.y;
        const scale = Math.max(38, Math.hypot(dx, dy));
        this.touch.dx = dx / scale;
        this.touch.dy = dy / scale;
    }

    private touchEnd(event: EventTouch): void {
        if (event.getID() === this.touch?.id) this.touch = undefined;
    }

    private localPoint(event: EventTouch): Vec3 {
        const { x, y } = event.getUILocation();
        return this.board.getComponent(UITransform)!.convertToNodeSpaceAR(new Vec3(x, y, 0));
    }

    private pause(): void {
        if (this.coop) { this.actions.leave(); return; }
        if (this.battle?.phase !== 'playing') return;
        this.paused = true;
        this.clearInput();
        this.draw(this.battle);
        this.showDialog();
    }

    private showDialog(): void {
        const battle = this.battle!;
        let buttons: string[];
        if (this.paused) {
            this.dialogTitle.string = '战斗暂停';
            this.dialogText.string = battle.chapter.name;
            buttons = ['继续战斗', '退出关卡'];
        } else if (battle.phase === 'upgrade') {
            this.dialogTitle.string = `升到 ${battle.level} 级`;
            const { weapons, weaponLimit, passives, passiveLimit } = battle.buildSlots;
            this.dialogText.string = `武器与防御 ${weapons}/${weaponLimit}   ·   被动 ${passives}/${passiveLimit}`;
            buttons = battle.choices.map(({ id, name }) => `${name}   Lv.${battle.rank(id) + 1}`);
            if (this.coop && !buttons.length) {
                this.dialogTitle.string = '等待队友';
                this.dialogText.string = '队友正在选择强化';
            }
        } else {
            const won = battle.phase === 'won';
            playSound(won ? 'won' : 'lost');
            this.dialogTitle.string = won ? (this.coop ? '合作通关' : '关卡通关') : '战斗失败';
            this.dialogText.string = won ? this.resultMessage || '正在保存通关记录…' : `击退 ${battle.kills} 个敌人`;
            buttons = won ? ['返回营地'] : ['重新挑战', '返回营地'];
            if (this.coop) {
                this.dialogText.string = `击退 ${battle.kills} 个敌人`;
                buttons = ['返回合作房间'];
            }
        }
        this.dialogButtons.forEach(({ control, text, detail }, index) => {
            const choice = !this.paused && battle.phase === 'upgrade' ? battle.choices[index] : undefined;
            control.node.active = index < buttons.length;
            control.interactable = !this.busy;
            text.string = buttons[index] ?? '';
            text.node.setPosition(0, choice ? 14 : 0);
            detail.node.active = !!choice;
            if (choice) {
                const recipe = battle.chapter.encounter && battle.evolutionFor(choice.id);
                const category = choice.category === 'weapon' ? '武器' : choice.category === 'defense' ? '防御' : '被动';
                let tip = '';
                if (recipe && recipe.weaponId === choice.id) {
                    tip = `\n满级 + ${battle.skillName(recipe.passiveId)} · 宝箱进化 ${recipe.name}`;
                } else if (recipe && !battle.rank(recipe.passiveId)) {
                    tip = `\n用于 ${battle.skillName(recipe.weaponId)} 的超武进化`;
                }
                detail.string = `${category} · ${choice.description}${tip}`;
            } else {
                detail.string = '';
            }
        });
        this.dialog.active = true;
    }

    private dialogAction(index: number): void {
        const battle = this.battle!;
        if (this.coop) {
            if (battle.phase !== 'upgrade') {
                this.actions.leave();
                return;
            }
            const upgrade = this.coop.upgradeInput(this.slot, index);
            if (!upgrade) return;
            this.pendingUpgrade = upgrade;
            this.dialogText.string = '等待同步强化…';
            this.dialogButtons.forEach(({ control }) => { control.interactable = false; });
            return;
        }
        if (this.paused && index === 0) {
            this.paused = false;
            this.dialog.active = false;
        } else if (battle.phase === 'upgrade') {
            const choice = battle.choices[index];
            if (!choice) return;
            battle.choose(choice.id);
            this.dialog.active = false;
            if (battle.choices.length) this.showDialog();
        } else if (battle.phase === 'lost' && index === 0) {
            this.actions.start(battle.chapter);
        } else {
            this.actions.leave();
        }
    }

    private drawGround(chapter: Chapter): void {
        const g = this.background;
        g.clear();
        this.drawViewportGround(chapter);
        const terrain = chapter.mapType === 'solo' ? campaignTerrain(chapter.id) : undefined;
        if (terrain) {
            rect(g, -200, -265, 400, 530, new Color(terrain.floor), 0);
            drawCampaignTerrain(g, terrain);
            return;
        }
        const accent = stageColors[chapter.id - 1] ?? muted;
        const trim = new Color(accent.r, accent.g, accent.b, 80);
        for (let x = -168; x <= 168; x += 42) rect(g, x, -260, 1, 520, grid, 0);
        for (let y = -252; y <= 252; y += 42) rect(g, -195, y, 390, 1, grid, 0);
        for (const side of [-1, 1]) {
            const x = side * 190;
            line(g, { x, y: -253 }, { x, y: 253 }, 2, trim);
            for (let y = -236; y <= 236; y += 44) {
                line(g, { x: x - side * 10, y: y - 4 }, { x, y: y + 4 }, 2, trim);
            }
        }
        ring(g, 0, 0, 96, 2, trim);
        ring(g, 0, 0, 104, 1, trim);
        for (let i = 0; i < 8; i++) {
            const a = i * Math.PI / 4;
            line(g, { x: 95 * Math.cos(a), y: 95 * Math.sin(a) },
                { x: 112 * Math.cos(a), y: 112 * Math.sin(a) }, 3, trim);
        }
    }

    private drawViewportGround(chapter: Chapter): void {
        this.viewportGround.clear();
        const { width, height } = this.viewport;
        const terrain = chapter.mapType === 'solo' ? campaignTerrain(chapter.id) : undefined;
        const color = terrain ? new Color(terrain.floor) : stageFloors[chapter.id - 1] ?? ground;
        rect(this.viewportGround, -width / 2, -height / 2, width, height, color, 8);
    }

    private draw(battle: Battle, now = battle.time): void {
        this.battleSounds.update(battle.effects, now, playSound);
        const { player } = battle;
        const zoom = this.world.scale.x;
        const panLimit = (arenaWidth * zoom - this.viewport.width) / 2;
        const cameraX = Math.max(-panLimit, Math.min(panLimit, -player.x * zoom));
        this.world.setPosition(cameraX, 0);
        const shake = battle.effects.reduce((strength, effect) => {
            const power = effect.kind === 'slam' || (effect.kind === 'kill' && effect.enemyKind === 'boss') ? 4 :
                effect.kind === 'rail' ? 3.2 : effect.kind === 'meteor' || effect.kind === 'hurt' ? 2.2 : effect.kind === 'combo' ? 1.7 : 0;
            return Math.max(strength, power * Math.max(0, 1 - (now - effect.start) / 0.21) ** 2);
        }, 0);
        this.actionLayer.setPosition(Math.sin(now * 113) * shake, Math.cos(now * 91) * shake * 0.6);
        const g = this.entities;
        g.clear();
        this.vfx.drawGround(this.groundEffects, battle, now);
        for (const crystal of battle.crystals) {
            const glow = 0.65 + 0.35 * Math.sin(battle.time * 6 + crystal.x);
            circle(g, crystal.x, crystal.y, 7 + glow * 3, new Color(105, 232, 208, 42));
            g.fillColor = crystalColor;
            g.moveTo(crystal.x, crystal.y + 6);
            g.lineTo(crystal.x + 4, crystal.y);
            g.lineTo(crystal.x, crystal.y - 6);
            g.lineTo(crystal.x - 4, crystal.y);
            g.close();
            g.fill();
        }
        const units = [
            ...battle.enemies.map(enemy => ({ y: enemy.y, enemy })),
            ...battle.players.map((ranger, slot) => ({ y: ranger.y, slot })),
        ].sort((a, b) => b.y - a.y);
        let bossHealth: number | undefined;
        for (const unit of units) {
            if ('slot' in unit) {
                battle.asPlayer(unit.slot, () => {
                    const ranger = battle.player;
                    if (this.coop) ring(g, ranger.x, ranger.y - 4, 15, 2, unit.slot === this.slot ? crystalColor : gold);
                    drawRanger(g, battle, now);
                });
                continue;
            }
            const enemy = unit.enemy;
            drawMonster(g, enemy, battle, now);
            const { x, y, radius, kind } = enemy;
            if (enemy.elite) ring(g, x, y - radius * 0.35, radius + 5, 2, gold);
            if (kind === 'boss') bossHealth = enemy.hp / enemy.maxHP;
            else if (enemy.elite || enemy.hp < enemy.maxHP) {
                const barY = y + radius + 8;
                rect(g, x - radius, barY, radius * 2, 3, shadow, 1);
                rect(g, x - radius, barY, radius * 2 * enemy.hp / enemy.maxHP, 3, enemy.elite ? gold : health, 1);
            }
        }
        for (const bullet of battle.bullets) {
            const color = bullet.side || bullet.hits ? fxColors.orbit : bullet.scatter ? fxColors.fire : gold;
            line(g, { x: bullet.x - bullet.dx * 0.049, y: bullet.y - bullet.dy * 0.049 }, bullet, bullet.side ? 4 : 6, tint(color, 0.38));
            line(g, { x: bullet.x - bullet.dx * 0.03, y: bullet.y - bullet.dy * 0.03 }, bullet, bullet.side ? 2 : 3, color);
            circle(g, bullet.x, bullet.y, bullet.side ? 2.5 : 3.5, fxColors.white);
        }
        for (const bullet of battle.enemyBullets) {
            const tail = { x: bullet.x - bullet.aim.x * 18, y: bullet.y - bullet.aim.y * 18 };
            line(g, tail, bullet, bullet.radius, tint(fxColors.acid, 0.58));
            circle(g, bullet.x, bullet.y, bullet.radius, fxColors.slam);
            circle(g, bullet.x, bullet.y, bullet.radius - 1.6, fxColors.acid);
            circle(g, bullet.x, bullet.y, 2.3, fxColors.white);
        }
        battle.players.forEach((_, slot) => battle.asPlayer(slot, () => this.drawBlades(g, battle)));
        this.lighting.draw(battle, now);
        this.vfx.draw(this.effects, battle, now);
        this.viewportOverlay.clear();
        if (bossHealth !== undefined) {
            const barY = this.viewport.height / 2 - 23;
            rect(this.viewportOverlay, -103, barY, 206, 9, shadow, 4);
            rect(this.viewportOverlay, -100, barY + 2, 200 * bossHealth, 5, health, 2);
        }
        if (this.touch) {
            const { x, y, dx, dy } = this.touch;
            circle(this.viewportOverlay, x, y, 34, joystickBase);
            circle(this.viewportOverlay, x + dx * 24, y + dy * 24, 13, joystickKnob);
        }

        const remaining = Math.max(0, Math.ceil(battle.chapter.duration - battle.time));
        const minutes = Math.floor(remaining / 60).toString().padStart(2, '0');
        const seconds = (remaining % 60).toString().padStart(2, '0');
        this.timer.string = remaining ? `怪潮 ${minutes}:${seconds}` : '首领战';
        const wave = [...battle.chapter.waves].reverse().find(item => battle.time >= item.at);
        const waveIndex = wave ? battle.chapter.waves.indexOf(wave) + 1 : 1;
        const danger = battle.enemyWarnings.length > 0;
        const evolution = battle.effects.find(effect => effect.kind === 'evolution')?.evolution;
        const supply = battle.effects.find(effect => Object.prototype.hasOwnProperty.call(supplyNames, effect.kind));
        this.alert.string = battle.phase === 'won' ? '首领已击败' : battle.phase === 'lost' ? '' :
            battle.bossWarning || danger ? '危险 · 离开红色预警区' :
            evolution ? `超武进化 · ${evolution.name}` :
            battle.effects.some(effect => effect.kind === 'boss') ? '首领来袭' :
            battle.effects.some(effect => effect.kind === 'elite') ? '精英来袭 · 击败后掉落宝箱' :
            supply ? `已拾取 · ${supplyNames[supply.kind as keyof typeof supplyNames]}` :
            battle.pickups.some(pickup => pickup.kind === 'chest') ? '精英宝箱 · 靠近拾取' :
            remaining && wave && battle.time - wave.at < 1.35 ? `第 ${waveIndex} 波怪潮` : '';
        this.alert.color = battle.bossWarning || danger ? fxColors.slam : gold;
        let comboAge = Infinity;
        for (let i = battle.effects.length - 1; i >= 0; i--) {
            if (battle.effects[i].kind !== 'combo') continue;
            comboAge = now - battle.effects[i].start;
            break;
        }
        this.streak.string = battle.phase === 'playing' && battle.combo >= 3 ? `${battle.combo} 连杀` : '';
        const swell = 1 + 0.2 * Math.max(0, 1 - Math.abs(comboAge - 0.08) * 4);
        this.streak.node.setScale(swell, swell, 1);
        this.streak.color = comboAge < 0.25 ? fxColors.white : battle.combo >= 6 ? fxColors.neon : gold;
        const active = activeNames.filter(([id]) => battle.rank(id));
        this.hint.string = active.length ? active.map(([id, name]) => {
            const evolution = battle.isEvolved(id) && battle.evolutionFor(id);
            return evolution ? evolution.name : `${name} ${battle.rank(id)}${id === 'shield' && battle.shieldReady ? ' ◆' : ''}`;
        }).join('   ') : '拖动走位 · 停步开火';
        this.hint.color = active.length === 1 ? skillColors[active[0][0]] : active.length ? mint : muted;
        const xp = Math.min(1, battle.xp / battle.nextXP);
        if (this.coop) {
            const peer = battle.players[1 - this.slot];
            renderCoopHealth(this.coopHud.self, player.hp, player.maxHP);
            renderCoopHealth(this.coopHud.peer, peer.hp, peer.maxHP);
            this.coopHud.level.string = `等级 ${battle.level}`;
            this.coopHud.kills.string = `击退 ${battle.kills}`;
            this.coopHud.xp.clear();
            rect(this.coopHud.xp, -107, -3, 214, 6, coopPanel, 3);
            if (xp > 0) rect(this.coopHud.xp, -107, -3, 214 * xp, 6, coopExperience, 3);
            [player, peer].forEach(({ x, y, hp }, index) => {
                const marker = this.coopMarkers[index];
                const screenX = x * zoom + cameraX;
                const edge = this.viewport.width / 2;
                const markerY = Math.max(28 - this.viewport.height / 2, Math.min(this.viewport.height / 2 - 28, y * zoom + 31 * zoom));
                marker.string = index === 0 ? '你' : screenX < -edge ? '← 队友' : screenX > edge ? '队友 →' : '队友';
                marker.node.active = hp > 0;
                marker.node.setPosition(Math.max(24 - edge, Math.min(edge - 24, screenX)), markerY);
            });
            return;
        }
        this.stats.string = `生命 ${player.hp}/${player.maxHP}     等级 ${battle.level}     击退 ${battle.kills}`;
        this.bars.clear();
        rect(this.bars, -195, 2, 390, 7, teal, 3);
        rect(this.bars, -195, 2, 390 * player.hp / player.maxHP, 7, health, 3);
        rect(this.bars, -195, -7, 390, 4, teal, 2);
        rect(this.bars, -195, -7, 390 * xp, 4, crystalColor, 2);
    }
    private drawBlades(g: Graphics, battle: Battle): void {
        const { player, blades } = battle;
        if (blades.length) ring(g, player.x, player.y, 47, 1, new Color('#C3AEFF55'));
        for (const blade of blades) {
            const angle = Math.atan2(blade.y - player.y, blade.x - player.x);
            arc(g, player, 47, angle - 0.85, 0.82, 7, tint(fxColors.orbit, 0.19));
            arc(g, player, 49, angle - 0.6, 0.6, 2.4, fxColors.orbit);
            const dx = (blade.x - player.x) / 47;
            const dy = (blade.y - player.y) / 47;
            line(g, { x: blade.x + dy * 10, y: blade.y - dx * 10 },
                { x: blade.x - dy * 10, y: blade.y + dx * 10 }, 6, fxColors.orbit);
            circle(g, blade.x, blade.y, 3, cream);
        }
    }

}
