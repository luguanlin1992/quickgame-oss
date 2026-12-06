#pragma once

#include <cstdint>
#include <string>

struct IKCPCB;

class FrameKcpSocket final {
public:
    FrameKcpSocket() = default;
    ~FrameKcpSocket();

    FrameKcpSocket(const FrameKcpSocket &) = delete;
    FrameKcpSocket &operator=(const FrameKcpSocket &) = delete;

    bool open(const std::string &host, int port);
    bool send(const std::string &message);
    bool poll();
    std::string receive();
    void close();

private:
    static int output(const char *packet, int length, IKCPCB *, void *user);
    void reset();

    int socket_ = -1;
    IKCPCB *kcp_ = nullptr;
    bool failed_ = false;
    std::string incoming_;
};
