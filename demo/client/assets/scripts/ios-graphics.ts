import { Graphics, sys } from 'cc';

if (sys.isNative && sys.os === sys.OS.IOS) {
    const { onDisable, onEnable, destroyRenderData } = Graphics.prototype;
    const hiding = new WeakSet<Graphics>();

    // 界面隐藏时保留 Graphics 网格，清理仍由组件销毁负责。
    Graphics.prototype.onDisable = function (this: Graphics): void {
        hiding.add(this);
        try {
            onDisable.call(this);
        } finally {
            hiding.delete(this);
        }
    };

    Graphics.prototype.destroyRenderData = function (this: Graphics): void {
        if (!hiding.has(this)) destroyRenderData.call(this);
    };

    // Cocos 重新启用 Graphics 时会更新材质实例，需要把已有网格绑定到当前材质。
    Graphics.prototype.onEnable = function (this: Graphics): void {
        onEnable.call(this);
        const material = this.getMaterialInstance(0);
        if (!this.model || !material) return;

        for (let i = 0; i < this.model.subModels.length; i++) {
            this.model.setSubModelMaterial(i, material);
        }
    };
}
