// Threads of one program do valid socket calls on the same few numbers at random, so that closes meet waits, and the
// program is ended from outside at a random moment. race <children> [<ms at most before the end>]
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <spawn.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/eventfd.h>
#include <sys/random.h>
#include <sys/socket.h>
#include <sys/uio.h>
#include <sys/wait.h>
#include <unistd.h>
static __thread uint64_t x;
static uint64_t r(void) { x ^= x << 13; x ^= x >> 7; return x ^= x << 17; }
static char big[300000];
static int F(void) { return 3 + r() % 40; }
static void quick(int s) { struct timeval t = {0, 1000 * (1 + r() % 30)}; setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &t, sizeof t); setsockopt(s, SOL_SOCKET, SO_SNDTIMEO, &t, sizeof t); }
static void handler(int s) {}
static void *ask(void *none) {
  getrandom(&x, 8, 0); x |= 1;
  static const char *where[] = {"127.0.0.1", "127.0.0.1", "127.0.0.1", "0.0.0.0", "10.9.0.2", "10.9.0.1", "10.9.0.1"};
  static const int ports[] = {7, 9, 1, 21, 19, 20};
  for (long i = 0; i < 30000; i++) {
    int f = F(), g = F(), s[2], n = 1;
    struct sockaddr_in a = {AF_INET, htons(6000 + r() % 4)}; socklen_t l = sizeof a;
    const char *w = where[r() % 7]; inet_aton(w, &a.sin_addr);
    if (w[1] == '0' && w[3] == '9' && w[7] == '1') a.sin_port = htons(ports[r() % 6]);
    struct iovec io[3] = {{big + r() % 1000, r() % 3 ? r() % 2000 : r() % 250000}, {big, r() % 100}, {big + 5000, r() % 70000}};
    struct msghdr m = {.msg_iov = io, .msg_iovlen = 1 + r() % 3};
    struct mmsghdr mm[3] = {{m}, {m}, {m}};
    struct epoll_event e = {(r() % 2 ? EPOLLIN : 0) | (r() % 2 ? EPOLLOUT : 0) | (r() % 2 ? EPOLLET : 0) | (r() % 4 ? 0 : EPOLLONESHOT) | EPOLLRDHUP, {.u32 = f}}, got[8];
    struct pollfd p[3] = {{f, POLLIN | POLLOUT}, {g, POLLIN}, {F(), POLLOUT}};
    struct linger li = {1, 0};
    int flags = r() % 3 ? MSG_DONTWAIT : 0;
    switch (r() % 24) {
      case 0: case 1: s[0] = socket(AF_INET, (r() % 5 ? SOCK_STREAM : SOCK_DGRAM) | (r() % 2 ? SOCK_NONBLOCK : 0), 0); if (s[0] >= 0) { quick(s[0]); if (r() % 2) dup2(s[0], f), close(s[0]); } break;
      case 2: setsockopt(f, SOL_SOCKET, SO_REUSEADDR, &n, 4); bind(f, (void *)&a, sizeof a); listen(f, 1 + r() % 200); break;
      case 3: case 4: case 5: connect(f, (void *)&a, sizeof a); break;
      case 6: case 7: s[0] = accept4(f, (void *)&a, &l, r() % 2 ? SOCK_NONBLOCK : 0); if (s[0] >= 0) quick(s[0]); break;
      case 8: send(f, big, io[0].iov_len, flags | MSG_NOSIGNAL); break;
      case 9: writev(f, io, 3); break;
      case 10: sendmsg(f, &m, flags | MSG_NOSIGNAL); break;
      case 11: sendmmsg(f, mm, 3, flags | MSG_NOSIGNAL); break;
      case 12: recv(f, big + 1000, io[2].iov_len, flags); break;
      case 13: readv(f, io, 3); break;
      case 14: if (r() % 2) recvmsg(f, &m, flags); else recvmmsg(f, mm, 3, flags, 0); break;
      case 15: case 16: close(f); break;
      case 17: dup2(f, g); break;
      case 18: shutdown(f, r() % 3); break;
      case 19: if (r() % 4 == 0) { s[0] = epoll_create1(0); if (s[0] >= 0) dup2(s[0], 50 + r() % 3), close(s[0]); } else epoll_ctl(50 + r() % 3, 1 + r() % 3, f, &e); break;
      case 20: epoll_wait(50 + r() % 3, got, 8, r() % 5); break;
      case 21: poll(p, 3, r() % 5); break;
      case 22: if (r() % 3 == 0) setsockopt(f, SOL_SOCKET, SO_LINGER, &li, sizeof li); else if (r() % 2) fcntl(f, F_SETFL, r() % 2 ? O_NONBLOCK : 0); else setsockopt(f, SOL_SOCKET, SO_KEEPALIVE, &n, 4); break;
      case 23: if (r() % 3 == 0 && socketpair(AF_UNIX, SOCK_STREAM | (r() % 2 ? SOCK_NONBLOCK : 0), 0, s) == 0) { quick(s[0]); quick(s[1]); } else if (r() % 8 == 0) kill(getpid(), SIGUSR1); break;
    }
  }
  return 0;
}
int main(int count, char **words) {
  setvbuf(stdout, 0, _IOLBF, 0);
  signal(SIGPIPE, SIG_IGN);
  if (count > 1 && atoi(words[1])) {
    getrandom(&x, 8, 0); x |= 1;
    int most = count > 2 ? atoi(words[2]) : 300, ended = 0;
    for (int i = 0; i < atoi(words[1]); i++) {
      char *w[] = {"race", "0", 0};
      int id, how, waited = 0, until = 1 + r() % most;
      if (posix_spawn(&id, "/race", 0, 0, w, 0)) return printf("no child\n"), 1;
      while (waitpid(id, &how, WNOHANG) == 0) { usleep(1000); if (++waited == until) kill(id, 9); }
      ended += how == 9;
    }
    printf("race: %d children, %d were ended from outside\n", atoi(words[1]), ended);
    return 0;
  }
  struct sigaction sa = {.sa_handler = handler, .sa_flags = SA_RESTART}; sigaction(SIGUSR1, &sa, 0);
  pthread_t t[3];
  for (int i = 0; i < 3; i++) pthread_create(&t[i], 0, ask, 0);
  ask(0);
  return 0;
}
