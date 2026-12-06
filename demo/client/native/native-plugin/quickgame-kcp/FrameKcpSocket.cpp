#include "FrameKcpSocket.h"
#include "third_party/kcp/ikcp.h"

#include <cerrno>
#include <chrono>
#include <cstdlib>
#include <fcntl.h>
#include <netdb.h>
#include <sys/socket.h>
#include <unistd.h>

namespace {
constexpr int mtu = 1200;
constexpr int maxRequestsInFlight = 64;
constexpr size_t maxRequestSize = 512;
constexpr size_t maxResponseSize = 1024 * 1024;

uint32_t monotonicMillis() {
    using namespace std::chrono;
    const auto millis = duration_cast<milliseconds>(steady_clock::now().time_since_epoch());
    return static_cast<uint32_t>(millis.count());
}
} // namespace

FrameKcpSocket::~FrameKcpSocket() {
    reset();
}

bool FrameKcpSocket::open(const std::string &host, int port) {
    reset();
    if (host.empty() || port < 1 || port > 65535) return false;

    const auto service = std::to_string(port);
    addrinfo hints{};
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_DGRAM;
    hints.ai_protocol = IPPROTO_UDP;
    hints.ai_flags = AI_NUMERICSERV;
    addrinfo *addresses = nullptr;
    if (getaddrinfo(host.c_str(), service.c_str(), &hints, &addresses) != 0) return false;
    for (const auto *address = addresses; address; address = address->ai_next) {
        const int fd = ::socket(address->ai_family, address->ai_socktype, address->ai_protocol);
        if (fd < 0) continue;
        if (fcntl(fd, F_SETFL, O_NONBLOCK) == 0 &&
            fcntl(fd, F_SETFD, FD_CLOEXEC) == 0 &&
            ::connect(fd, address->ai_addr, address->ai_addrlen) == 0) {
            socket_ = fd;
            break;
        }
        ::close(fd);
    }
    freeaddrinfo(addresses);
    if (socket_ < 0) return false;

    kcp_ = ikcp_create(arc4random(), this);
    if (!kcp_ || ikcp_setmtu(kcp_, mtu) != 0) {
        reset();
        return false;
    }
    ikcp_setoutput(kcp_, output);
    ikcp_nodelay(kcp_, 1, 10, 2, 1);
    ikcp_wndsize(kcp_, 128, 128);
    kcp_->stream = 1;
    ikcp_update(kcp_, monotonicMillis());
    return true;
}

bool FrameKcpSocket::send(const std::string &message) {
    if (!kcp_ || failed_ || message.empty() || message.size() > maxRequestSize ||
        message.find('\n') != std::string::npos || ikcp_waitsnd(kcp_) >= maxRequestsInFlight) {
        return false;
    }
    const auto line = message + '\n';
    const auto length = static_cast<int>(line.size());
    if (ikcp_send(kcp_, line.data(), length) != length) return false;
    ikcp_update(kcp_, monotonicMillis());
    ikcp_flush(kcp_);
    return !failed_;
}

bool FrameKcpSocket::poll() {
    if (!kcp_ || failed_) return false;
    char packet[2048];
    for (int i = 0; i < 128; ++i) {
        const auto length = ::recv(socket_, packet, sizeof(packet), 0);
        if (length < 0) {
            if (errno == EINTR) continue;
            if (errno == EAGAIN || errno == EWOULDBLOCK) break;
            return false;
        }
        if (length > 0) ikcp_input(kcp_, packet, length);
    }
    ikcp_update(kcp_, monotonicMillis());
    for (int length = ikcp_peeksize(kcp_); length > 0; length = ikcp_peeksize(kcp_)) {
        if (incoming_.size() + static_cast<size_t>(length) > maxResponseSize) return false;
        const auto start = incoming_.size();
        incoming_.resize(start + static_cast<size_t>(length));
        if (ikcp_recv(kcp_, incoming_.data() + start, length) != length) return false;
    }
    return !failed_;
}

std::string FrameKcpSocket::receive() {
    const auto end = incoming_.find('\n');
    if (end == std::string::npos) return {};
    auto message = incoming_.substr(0, end);
    incoming_.erase(0, end + 1);
    return message;
}

void FrameKcpSocket::close() {
    send(R"({"type":"leave"})");
    reset();
}

int FrameKcpSocket::output(const char *packet, int length, IKCPCB *, void *user) {
    auto &self = *static_cast<FrameKcpSocket *>(user);
    const auto written = ::send(self.socket_, packet, static_cast<size_t>(length), 0);
    if (written == length) return 0;
    if (written < 0 && errno != EAGAIN && errno != EWOULDBLOCK && errno != EINTR && errno != ENOBUFS) {
        self.failed_ = true;
    }
    return -1;
}

void FrameKcpSocket::reset() {
    if (kcp_) ikcp_release(kcp_);
    if (socket_ >= 0) ::close(socket_);
    kcp_ = nullptr;
    socket_ = -1;
    failed_ = false;
    incoming_.clear();
}
