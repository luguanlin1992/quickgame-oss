#include "FrameKcpSocket.h"

#include "bindings/sebind/sebind.h"
#include "plugins/Plugins.h"

namespace {
bool registerFrameKcp(se::Object *global) {
    sebind::class_<FrameKcpSocket> socket("QuickGameFrameKcp");
    socket.constructor<>()
        .function("open", &FrameKcpSocket::open)
        .function("send", &FrameKcpSocket::send)
        .function("poll", &FrameKcpSocket::poll)
        .function("receive", &FrameKcpSocket::receive)
        .function("close", &FrameKcpSocket::close);
    return socket.install(global);
}

void loadFrameKcp() {
    using namespace cc::plugin;
    static Listener listener(BusType::SCRIPT_ENGINE);
    listener.receive([](ScriptEngineEvent event) {
        if (event == ScriptEngineEvent::POST_INIT) {
            se::ScriptEngine::getInstance()->addRegisterCallback(registerFrameKcp);
        }
    });
}
} // namespace

CC_PLUGIN_ENTRY(quickgame_frame_kcp, loadFrameKcp);
