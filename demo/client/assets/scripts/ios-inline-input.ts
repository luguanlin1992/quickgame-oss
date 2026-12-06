import { EditBox, native, Node, sys, UITransform, Vec3, view } from 'cc';

const containers = new WeakMap<EditBox, Node>();
type InputEvent = 'input' | 'confirm' | 'complete' | 'keyboard';

export function useIOSInlineInput(input: EditBox, container: Node): void {
    if (sys.isNative && sys.os === sys.OS.IOS) containers.set(input, container);
}

if (sys.isNative && sys.os === sys.OS.IOS) {
    let focused: IOSInlineInput | undefined;
    const bridgeClass = 'QuickGameInlineInput';
    const colorValue = ({ r, g, b }: { r: number; g: number; b: number }) => (r << 16) | (g << 8) | b;

    class IOSInlineInput extends EditBox._EditBoxImpl {
        private container?: Node;
        private position?: Vec3;

        public beginEditing(): void {
            if (this._editing) return;
            const input = this._delegate;
            const container = input && containers.get(input);
            const textLabel = input?.textLabel;
            const placeholder = input?.placeholderLabel;
            focused?.endEditing();
            if (!input || !container || !textLabel || !placeholder || !native.reflection) {
                super.beginEditing();
                return;
            }

            const transform = input.node.getComponent(UITransform)!;
            const textTransform = textLabel.node.getComponent(UITransform)!;
            const origin = textTransform.convertToWorldSpaceAR(new Vec3(
                -textTransform.anchorX * textTransform.width, -transform.height / 2 - textLabel.node.position.y,
            ));
            const pixelRatio = view.getDevicePixelRatio();
            const scaleX = view.getScaleX() / pixelRatio;
            const scaleY = view.getScaleY() / pixelRatio;
            const viewport = view.getViewportRect();
            const options = {
                x: origin.x * scaleX + viewport.x / pixelRatio,
                y: origin.y * scaleY + viewport.y / pixelRatio,
                width: textTransform.width * textLabel.node.worldScale.x * scaleX,
                height: transform.height * input.node.worldScale.y * scaleY,
                fontSize: textLabel.fontSize * textLabel.node.worldScale.y * scaleY,
                color: colorValue(textLabel.color),
                placeholderColor: colorValue(placeholder.color),
                text: input.string,
                placeholder: input.placeholder,
                password: input.inputFlag === EditBox.InputFlag.PASSWORD,
                maxLength: input.maxLength,
            };
            this.container = container;
            this.position = container.position.clone();
            focused = this;
            if (!native.reflection.callStaticMethod(bridgeClass, 'show:', JSON.stringify(options))) {
                focused = undefined;
                this.container = undefined;
                this.position = undefined;
                super.beginEditing();
                return;
            }
            this._editing = true;
            textLabel.node.active = false;
            placeholder.node.active = false;
            input._editBoxEditingDidBegan();
        }

        public endEditing(): void {
            if (focused !== this) {
                super.endEditing();
                return;
            }
            focused = undefined;
            const reflection = native.reflection;
            if (reflection) Reflect.apply(reflection.callStaticMethod, reflection, [bridgeClass, 'hide']);
            this.shiftForKeyboard(0);
            this.container = undefined;
            this.position = undefined;
            this._editing = false;
            const input = this._delegate;
            if (!input) return;
            if (input.textLabel) input.textLabel.node.active = true;
            if (input.placeholderLabel) input.placeholderLabel.node.active = true;
            input._editBoxEditingDidEnded();
        }

        public handleEvent(event: InputEvent, value: string | number): void {
            if (event === 'keyboard') {
                this.shiftForKeyboard(Number(value));
                return;
            }
            const input = this._delegate;
            if (!input) return;
            const text = String(value);
            if (input.string !== text) input._editBoxTextChanged(text);
            if (event !== 'input') this.endEditing();
            if (event === 'confirm') input._editBoxEditingReturn();
        }

        private shiftForKeyboard(offset: number): void {
            if (!this.container?.isValid || !this.position) return;
            const parentScale = this.container.parent?.worldScale.y ?? 1;
            const y = this.position.y + offset * view.getDevicePixelRatio() / (view.getScaleY() * parentScale);
            this.container.setPosition(this.position.x, y, this.position.z);
        }
    }

    EditBox._EditBoxImpl = IOSInlineInput;
    const bridge = globalThis as typeof globalThis & {
        quickGameInlineInputEvent?: (event: InputEvent, value: string | number) => void;
    };
    bridge.quickGameInlineInputEvent = (event, value) => focused?.handleEvent(event, value);
}
