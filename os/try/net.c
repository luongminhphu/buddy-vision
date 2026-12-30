// Talks with others in the house (wire.py) and with itself, as Linux's programs do.
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <ifaddrs.h>
#include <net/if.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/eventfd.h>
#include <sys/ioctl.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/uio.h>
#include <time.h>
#include <unistd.h>

static int wrong, line;
#define IS(what, want) do { line = __LINE__; long is_ = (what), want_ = (want); if (is_ != want_) { printf("line %d WRONG: %s is %ld, not %ld (%s)\n", __LINE__, #what, is_, want_, strerror(errno)); wrong++; } } while (0)
#define FAILS(what, how) do { line = __LINE__; errno = 0; long got = (what); if (got != -1 || errno != how) { printf("line %d WRONG: %s is %ld, %s, not %s\n", __LINE__, #what, got, strerror(errno), strerror(how)); wrong++; } } while (0)

static const char *house = "10.9.0.1";

static double now(void) { struct timespec t; clock_gettime(CLOCK_MONOTONIC, &t); return t.tv_sec + t.tv_nsec / 1e9; }
static struct sockaddr_in at(const char *a, int port) { struct sockaddr_in s = {AF_INET, htons(port)}; inet_aton(a, &s.sin_addr); return s; }
static int ready(int s, int what, int ms) { struct pollfd p = {s, what}; return poll(&p, 1, ms) == 1 ? p.revents : 0; }

static int to(const char *a, int port) {
  int s = socket(AF_INET, SOCK_STREAM, 0);
  struct sockaddr_in there = at(a, port);
  if (connect(s, (void *)&there, sizeof there) == 0) return s;
  int e = errno;
  close(s);
  errno = e;
  return -1;
}

static void wait_for_address(void) {
  for (int i = 0; i < 1000; i++) {
    int s = to(house, 7);
    if (s >= 0) { close(s); return; }
    if (errno != ENETUNREACH) break;
    usleep(10000);
  }
  printf("no way to the house: %s WRONG\n", strerror(errno));
}

// Within the machine: the same as over the network, but at once.
static void inside(void) {
  char b[200000] = "";
  int s[2], n, yes = 1;
  signal(SIGPIPE, SIG_IGN);
  IS(socketpair(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0, s), 0);
  IS(fcntl(s[0], F_GETFD), FD_CLOEXEC);
  IS(write(s[0], "hello", 5), 5);
  IS(ioctl(s[1], FIONREAD, &n), 0); IS(n, 5);
  IS(ready(s[1], POLLIN | POLLOUT, 0), POLLIN | POLLOUT);
  IS(read(s[1], b, 100), 5);
  FAILS(recv(s[1], b, 100, MSG_DONTWAIT), EAGAIN);
  IS(shutdown(s[0], SHUT_WR), 0);
  IS(ready(s[1], POLLIN | POLLRDHUP, 0), POLLIN | POLLRDHUP);
  IS(read(s[1], b, 100), 0);
  FAILS(send(s[0], "x", 1, MSG_NOSIGNAL), EPIPE);
  IS(write(s[1], "back", 4), 4);
  IS(read(s[0], b, 100), 4);
  close(s[1]);
  IS(ready(s[0], POLLIN, 0), POLLIN | POLLHUP);
  close(s[0]);

  int door = socket(AF_INET, SOCK_STREAM, 0);
  struct sockaddr_in a = at("127.0.0.1", 0), c;
  socklen_t long_ = sizeof a;
  IS(setsockopt(door, SOL_SOCKET, SO_REUSEADDR, &yes, 4), 0);
  IS(bind(door, (void *)&a, sizeof a), 0);
  IS(getsockname(door, (void *)&a, &long_), 0);
  FAILS(to("127.0.0.1", ntohs(a.sin_port)), ECONNREFUSED); // nobody listens yet
  IS(listen(door, 5), 0);
  long_ = 4;
  IS(getsockopt(door, SOL_SOCKET, SO_ACCEPTCONN, &n, &long_), 0); IS(n, 1);
  int other = socket(AF_INET, SOCK_STREAM, 0);
  FAILS(bind(other, (void *)&a, sizeof a), EADDRINUSE);
  FAILS(getpeername(other, (void *)&c, &long_), ENOTCONN);
  FAILS(write(other, "x", 1), EPIPE);
  close(other);
  fcntl(door, F_SETFL, O_NONBLOCK);
  FAILS(accept(door, 0, 0), EAGAIN);
  IS(ready(door, POLLIN, 0), 0);
  int x = to("127.0.0.1", ntohs(a.sin_port));
  IS(x >= 0, 1);
  IS(ready(door, POLLIN, 1000), POLLIN);
  long_ = sizeof c;
  int y = accept4(door, (void *)&c, &long_, SOCK_NONBLOCK);
  IS(y >= 0, 1); IS(long_, 16); IS(c.sin_family, AF_INET); IS(ntohl(c.sin_addr.s_addr), INADDR_LOOPBACK);
  struct sockaddr_in mine;
  IS(getsockname(x, (void *)&mine, &long_), 0); IS(mine.sin_port, c.sin_port);
  IS(getpeername(x, (void *)&mine, &long_), 0); IS(mine.sin_port, a.sin_port);
  FAILS(connect(x, (void *)&a, sizeof a), EISCONN);
  // All of it, through two threads, larger than what waits in between.
  static char big[3 << 20], back[sizeof big];
  for (int i = 0; i < sizeof big; i++) big[i] = i * 7 + (i >> 9);
  void *writes(void *p) { IS(write(*(int *)p, big, sizeof big), sizeof big); return 0; }
  pthread_t t;
  pthread_create(&t, 0, writes, &x);
  for (n = 0; n < sizeof big;) {
    if (!(ready(y, POLLIN, 2000) & POLLIN)) { printf("nothing came WRONG\n"); break; }
    long k = read(y, back + n, sizeof big - n);
    if (k <= 0) { IS(k, 1); break; }
    n += k;
  }
  pthread_join(t, 0);
  IS(memcmp(big, back, sizeof big), 0);
  struct timeval little = {0, 30000};
  IS(setsockopt(x, SOL_SOCKET, SO_RCVTIMEO, &little, sizeof little), 0);
  double since = now();
  FAILS(read(x, b, 1), EAGAIN);
  IS(now() - since > 0.029 && now() - since < 0.5, 1);
  // Someone who came and is not taken in yet when the door closes.
  int waits = to("127.0.0.1", ntohs(a.sin_port));
  close(door);
  ready(waits, POLLIN, 1000);
  IS(read(waits, b, 1) <= 0, 1);
  close(waits);
  close(x);
  IS(ready(y, POLLIN | POLLRDHUP, 1000) & (POLLIN | POLLRDHUP), POLLIN | POLLRDHUP);
  IS(read(y, b, 10), 0);
  close(y);
  FAILS(socket(AF_INET6, SOCK_STREAM, 0), EAFNOSUPPORT);
  FAILS(read(socket(AF_INET, SOCK_STREAM, 0), b, 1), ENOTCONN);
  FAILS(recv(1, b, 1, 0), ENOTSOCK);
}

// Lists of things to watch, with more than one way to be told.
static void watched(void) {
  int s[2], e = epoll_create1(0);
  struct epoll_event got[8];
  char b[100];
  socketpair(AF_UNIX, SOCK_STREAM, 0, s);
  struct epoll_event each = {EPOLLIN | EPOLLRDHUP | EPOLLET, {.u64 = 1}}, stays = {EPOLLIN, {.u64 = 2}}, once = {EPOLLIN | EPOLLONESHOT, {.u64 = 3}};
  int l = epoll_create1(0), o = epoll_create1(0);
  IS(epoll_ctl(e, EPOLL_CTL_ADD, s[0], &each), 0);
  FAILS(epoll_ctl(e, EPOLL_CTL_ADD, s[0], &each), EEXIST);
  IS(epoll_ctl(l, EPOLL_CTL_ADD, s[0], &stays), 0);
  IS(epoll_ctl(o, EPOLL_CTL_ADD, s[0], &once), 0);
  IS(epoll_wait(e, got, 8, 0), 0);
  write(s[1], "one", 3);
  IS(epoll_wait(e, got, 8, 100), 1); IS(got[0].data.u64, 1); IS(got[0].events, EPOLLIN);
  IS(epoll_wait(e, got, 8, 0), 0);
  IS(epoll_wait(l, got, 8, 100), 1); IS(epoll_wait(l, got, 8, 0), 1);
  IS(epoll_wait(o, got, 8, 100), 1); IS(epoll_wait(o, got, 8, 0), 0);
  write(s[1], "two", 3);
  IS(epoll_wait(e, got, 8, 100), 1); // more came, though it was not empty
  IS(epoll_wait(o, got, 8, 0), 0);
  IS(epoll_ctl(o, EPOLL_CTL_MOD, s[0], &once), 0);
  IS(epoll_wait(o, got, 8, 0), 1);
  IS(read(s[0], b, 100), 6);
  IS(epoll_wait(l, got, 8, 0), 0);
  shutdown(s[1], SHUT_WR);
  IS(epoll_wait(e, got, 8, 100), 1); IS(got[0].events, EPOLLIN | EPOLLRDHUP);
  IS(epoll_ctl(e, EPOLL_CTL_DEL, s[0], 0), 0);
  FAILS(epoll_ctl(e, EPOLL_CTL_DEL, s[0], 0), ENOENT);
  close(s[0]);
  IS(epoll_wait(l, got, 8, 0), 0);
  // Many on one list: only those with news are told of, in turn.
  static int many[600][2];
  for (int i = 0; i < 200; i++) {
    IS(pipe(many[i]), 0);
    struct epoll_event w = {EPOLLIN, {.u64 = i}};
    IS(epoll_ctl(e, EPOLL_CTL_ADD, many[i][0], &w), 0);
  }
  for (int i = 0; i < 200; i += 10) write(many[i][1], "x", 1);
  int seen[200] = {0};
  for (int k = 0; k < 5; k++) {
    int n = epoll_wait(e, got, 8, 100);
    IS(n, 8);
    for (int i = 0; i < n; i++) seen[got[i].data.u64]++;
  }
  for (int i = 0; i < 200; i++) IS(seen[i], i % 10 ? 0 : 2);
  for (int i = 0; i < 200; i++) close(many[i][0]), close(many[i][1]);
  close(e), close(l), close(o), close(s[1]);
}

// Calls that wait, and signals in the middle of them.
static int ends[2];
static pthread_t writer;
static long arrived, bent;
static unsigned char byte(long i) { return i * 31 + (i >> 11); }
static void nothing(int x) {}
static void *drinks(void *signals) {
  static unsigned char b[50000];
  long n;
  usleep(200000);
  if (signals) pthread_kill(writer, SIGUSR1), usleep(100000);
  while ((n = read(ends[1], b, sizeof b)) > 0) for (long i = 0; i < n; i++) bent += b[i] != byte(arrived++);
  return 0;
}
static void *pokes(void *x) { usleep(100000); pthread_kill(writer, SIGUSR1); usleep(100000); write(ends[0], "x", 1); return 0; }

static void signals(void) {
  static unsigned char one[70000], two[5000];
  char b[10];
  writer = pthread_self();
  pthread_t t;
  for (int i = 0; i < 70000; i++) one[i] = byte(i);
  for (int i = 0; i < 5000; i++) two[i] = byte(70000 + i);
  for (long round = 0; round < 2; round++) {
    struct iovec a = {one, sizeof one}, c = {two, sizeof two};
    struct mmsghdr m[2] = {{{.msg_iov = &a, .msg_iovlen = 1}}, {{.msg_iov = &c, .msg_iovlen = 1}}};
    sigaction(SIGUSR1, &(struct sigaction){.sa_handler = nothing, .sa_flags = SA_RESTART}, 0);
    arrived = bent = 0;
    IS(socketpair(AF_UNIX, SOCK_STREAM, 0, ends), 0);
    pthread_create(&t, 0, drinks, (void *)round);
    int n = sendmmsg(ends[0], m, 2 - round, 0);
    long said = m[0].msg_len + (n > 1 ? m[1].msg_len : 0);
    close(ends[0]), pthread_join(t, 0), close(ends[1]);
    IS(arrived, said);
    IS(bent, 0);
  }
  // Without SA_RESTART a call that waits ends, and with a time it always does. Else it is made again.
  for (int round = 0; round < 3; round++) {
    IS(socketpair(AF_UNIX, SOCK_STREAM, 0, ends), 0);
    sigaction(SIGUSR1, &(struct sigaction){.sa_handler = nothing, .sa_flags = round ? SA_RESTART : 0}, 0);
    if (round == 1) setsockopt(ends[1], SOL_SOCKET, SO_RCVTIMEO, &(struct timeval){5}, sizeof(struct timeval));
    pthread_create(&t, 0, pokes, 0);
    if (round < 2) FAILS(read(ends[1], b, 10), EINTR); else IS(read(ends[1], b, 10), 1);
    pthread_join(t, 0), close(ends[0]), close(ends[1]);
  }
  signal(SIGUSR1, SIG_DFL);
}

// One program connects to itself until nothing is left for that. Others still get a socket.
static void hog(void) {
  static int s[600];
  int door = socket(AF_INET, SOCK_STREAM, 0), n = 0, more;
  struct sockaddr_in a = at("127.0.0.1", 6100);
  IS(bind(door, (void *)&a, sizeof a), 0);
  IS(listen(door, 200), 0);
  for (; n < 600 && (s[n] = socket(AF_INET, SOCK_STREAM, 0)) >= 0; n++) {
    fcntl(s[n], F_SETFL, O_NONBLOCK);
    if (connect(s[n], (void *)&a, sizeof a) && errno == ENOBUFS) break;
    if (n % 100 == 99) { close(door); a.sin_port++; door = dup2(socket(AF_INET, SOCK_STREAM, 0), 900 + n / 100); bind(door, (void *)&a, sizeof a); listen(door, 200); }
  }
  IS(errno, ENOBUFS);
  IS((more = socket(AF_INET, SOCK_STREAM, 0)) >= 0, 1);
  close(more), close(door);
  for (; n >= 0; n--) close(s[n]);
}

// Everything at its limits, for the longest visit to the kernel: as many lists as may watch one thing, and all 1024 numbers at once.
static void heavy(void) {
  int e[16], many = 0, thing = eventfd(0, EFD_NONBLOCK), again[255], s[2];
  unsigned long long u = 1;
  struct epoll_event w = {EPOLLIN};
  static struct pollfd p[1024];
  for (int i = 0; i < 16; i++) e[i] = epoll_create1(0);
  for (int k = 0; k < 255; k++) again[k] = dup(thing);
  for (int i = 0; i < 16; i++) for (int k = 0; k < 255; k++) many += epoll_ctl(e[i], EPOLL_CTL_ADD, again[k], &w) == 0;
  printf("net heavy: %d are watched\n", many);
  IS(write(thing, &u, 8), 8);
  IS(read(thing, &u, 8), 8);
  close(e[0]), close(e[15]);
  close(thing);
  for (int k = 0; k < 200; k++) close(again[k]);
  IS(socketpair(AF_UNIX, SOCK_STREAM, 0, s), 0);
  while (dup(s[0]) >= 0);
  for (int i = 0; i < 1024; i++) p[i] = (struct pollfd){i, POLLIN | POLLOUT};
  IS(poll(p, 1024, 0) > 0, 1);
}

static void outside(void) {
  static char big[2 << 20], back[sizeof big];
  for (int i = 0; i < sizeof big; i++) big[i] = i * 13 + (i >> 10);
  char b[70000];
  int n;
  socklen_t four = 4;
  FAILS(to(house, 1), ECONNREFUSED);
  // There and back at once, as it comes.
  int s = to(house, 7);
  IS(s >= 0, 1);
  fcntl(s, F_SETFL, O_NONBLOCK);
  long sent = 0, came = 0;
  double since = now();
  while (came < sizeof big && now() - since < 60) {
    int r = ready(s, POLLIN | (sent < sizeof big ? POLLOUT : 0), 1000);
    if (r & POLLOUT) { long k = write(s, big + sent, sizeof big - sent > 50000 ? 50000 : sizeof big - sent); if (k > 0) sent += k; else IS(errno, EAGAIN); }
    if (r & POLLIN) { long k = read(s, back + came, sizeof big - came); if (k > 0) came += k; else if (k == 0 || errno != EAGAIN) { IS(k, 1); break; } }
  }
  IS(came, sizeof big); IS(memcmp(big, back, sizeof big), 0);
  IS(shutdown(s, SHUT_WR), 0);
  IS(ready(s, POLLIN, 5000) & POLLIN, POLLIN);
  IS(read(s, b, 1), 0);
  close(s);
  // Without waiting.
  s = socket(AF_INET, SOCK_STREAM | SOCK_NONBLOCK, 0);
  struct sockaddr_in there = at(house, 7), who;
  FAILS(connect(s, (void *)&there, sizeof there), EINPROGRESS);
  IS(ready(s, POLLOUT, 5000), POLLOUT);
  IS(getsockopt(s, SOL_SOCKET, SO_ERROR, &n, &four), 0); IS(n, 0);
  FAILS(read(s, b, 1), EAGAIN);
  IS(write(s, "peek", 4), 4);
  IS(ready(s, POLLIN, 5000), POLLIN);
  IS(recv(s, b, 100, MSG_PEEK), 4); IS(recv(s, b, 2, 0), 2); IS(recv(s, b, 100, 0), 2);
  close(s);
  s = socket(AF_INET, SOCK_STREAM | SOCK_NONBLOCK, 0);
  there = at(house, 1);
  FAILS(connect(s, (void *)&there, sizeof there), EINPROGRESS);
  IS(ready(s, POLLOUT, 5000) & (POLLERR | POLLHUP), POLLERR | POLLHUP);
  IS(getsockopt(s, SOL_SOCKET, SO_ERROR, &n, &four), 0); IS(n, ECONNREFUSED);
  IS(getsockopt(s, SOL_SOCKET, SO_ERROR, &n, &four), 0); IS(n, 0);
  close(s);
  // The other breaks off.
  s = to(house, 9);
  do IS(write(s, "x", 1), 1); while (!ready(s, POLLIN, 1000)); // what says so may be lost, and is said once
  FAILS(read(s, b, 1), ECONNRESET);
  IS(read(s, b, 1), 0);
  FAILS(write(s, "x", 1), EPIPE);
  close(s);
  // Several parts.
  s = to(house, 7);
  struct iovec parts[] = {{"abc", 3}, {"", 0}, {"defgh", 5}}, into[] = {{b, 2}, {b + 10, 100}};
  IS(writev(s, parts, 3), 8);
  for (n = 0; n < 8;) { int k = recv(s, b + 200 + n, 8 - n, 0); if (k <= 0) break; n += k; }
  IS(memcmp(b + 200, "abcdefgh", 8), 0);
  IS(writev(s, parts, 3), 8);
  usleep(200000);
  IS(readv(s, into, 2) > 2, 1); IS(memcmp(b, "ab", 2), 0); IS(memcmp(b + 10, "cdefgh", 6), 0);
  close(s);
  // Datagrams of all sizes, whole or not at all.
  s = socket(AF_INET, SOCK_DGRAM, 0);
  there = at(house, 7);
  int sizes[] = {0, 1, 1472, 1473, 8000, 16000};
  for (int i = 0; i < 6; i++) {
    int size = sizes[i], got = -1;
    for (int k = 0; k < 20 && got != size; k++) { // the wire may lose it, or bring one from before a second time
      IS(sendto(s, big, size, 0, (void *)&there, sizeof there), size);
      if (ready(s, POLLIN, 300) & POLLIN) { socklen_t l = sizeof who; got = recvfrom(s, b, sizeof b, 0, (void *)&who, &l); }
    }
    IS(got, size); IS(memcmp(b, big, size), 0); IS(who.sin_port, htons(7)); IS(who.sin_addr.s_addr, there.sin_addr.s_addr);
    while (recv(s, b, 1, MSG_DONTWAIT) >= 0);
  }
  FAILS(sendto(s, big, 66000, 0, (void *)&there, sizeof there), EMSGSIZE);
  IS(connect(s, (void *)&there, sizeof there), 0);
  struct mmsghdr m[4] = {0};
  struct iovec p[4];
  for (int i = 0; i < 4; i++) p[i] = (struct iovec){big + i, 100 + i}, m[i].msg_hdr.msg_iov = &p[i], m[i].msg_hdr.msg_iovlen = 1;
  for (int i = 0, k; i < 4; i += k) if ((k = sendmmsg(s, m + i, 4 - i, 0)) < 1) { IS(k, 1); break; }
  IS(m[3].msg_len, 103);
  usleep(300000);
  for (int i = 0; i < 4; i++) p[i] = (struct iovec){b + i * 1000, i == 3 ? 50 : 1000};
  n = recvmmsg(s, m, 4, MSG_WAITFORONE, 0);
  for (int i = 0; n == 4 && i < 4; i++) { // the wire may change their order
    int cut = i == 3;
    IS(m[i].msg_len, cut ? 50 : m[i].msg_len); IS(m[i].msg_len >= 50 && m[i].msg_len <= 103, 1); IS(m[i].msg_hdr.msg_flags & MSG_TRUNC, cut ? MSG_TRUNC : 0);
  }
  // A group.
  struct ip_mreq group = {{inet_addr("239.255.255.250")}, {INADDR_ANY}};
  int g = socket(AF_INET, SOCK_DGRAM, 0), yes = 1;
  IS(setsockopt(g, SOL_SOCKET, SO_REUSEADDR, &yes, 4), 0);
  there = at("0.0.0.0", 3702);
  IS(bind(g, (void *)&there, sizeof there), 0);
  IS(setsockopt(g, IPPROTO_IP, IP_ADD_MEMBERSHIP, &group, sizeof group), 0);
  there = at("239.255.255.250", 7);
  for (int k = 0; k < 20; k++) {
    IS(sendto(g, "to all", 6, 0, (void *)&there, sizeof there), 6);
    if (ready(g, POLLIN, 300) & POLLIN) break;
  }
  IS(recv(g, b, 100, MSG_DONTWAIT), 6);
  close(g), close(s);
}

// About the network, as programs look it up.
static void about(void) {
  char b[4096];
  struct ifaddrs *all, *i;
  IS(getifaddrs(&all), 0);
  int here = 0;
  for (i = all; i; i = i->ifa_next) if (i->ifa_addr && i->ifa_addr->sa_family == AF_INET) {
    printf("%s %s", i->ifa_name, inet_ntoa(((struct sockaddr_in *)i->ifa_addr)->sin_addr));
    printf(" %s %x\n", inet_ntoa(((struct sockaddr_in *)i->ifa_netmask)->sin_addr), i->ifa_flags);
    here += !strcmp(i->ifa_name, "eth0") && (i->ifa_flags & (IFF_UP | IFF_RUNNING | IFF_MULTICAST)) == (IFF_UP | IFF_RUNNING | IFF_MULTICAST);
  }
  IS(here, 1);
  int f = open("/etc/resolv.conf", O_RDONLY);
  int n = read(f, b, 4095);
  IS(n, 20); IS(strncmp(b, "nameserver 10.9.0.1\n", 20), 0);
  f = open("/proc/net/arp", O_RDONLY);
  n = read(f, b, 4095);
  b[n > 0 ? n : 0] = 0;
  IS(strstr(b, "10.9.0.1  ") != 0, 1);
  for (int k = 0; k < 50 && time(0) < 1700000000; k++) usleep(500000); // after a lost question others are asked first
  IS(time(0) > 1700000000, 1);
  printf("%s", b);
}

// Those that wait long: nobody at an address, and a cable that is out.
static void slow(void) {
  char b[10];
  double since = now();
  FAILS(to("10.9.0.77", 7), EHOSTUNREACH);
  IS(now() - since < 5, 1);
  int s = to(house, 7);
  struct timeval little = {1, 0};
  setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &little, sizeof little);
  int longest = 0;
  for (since = now(); now() - since < 10;) {
    double sent = now();
    IS(send(s, "x", 1, 0), 1);
    while (recv(s, b, 1, 0) != 1) if (now() - sent > 20) { IS(0, 1); break; }
    int ms = (now() - sent) * 1000;
    if (ms > longest) longest = ms;
    usleep(100000);
  }
  printf("the longest answer took %d ms\n", longest);
}

// Serves whoever comes, all in one thread, until one says that that was all.
static void serves(int edge) {
  int e = epoll_create1(0), door = socket(AF_INET, SOCK_STREAM | SOCK_NONBLOCK, 0), here = 0, most = 0, all = 0;
  static struct { char b[200000]; int from, to, ended; } *c[2000];
  struct sockaddr_in a = at("0.0.0.0", 80);
  IS(bind(door, (void *)&a, sizeof a), 0);
  IS(listen(door, 128), 0);
  struct epoll_event w = {EPOLLIN, {.fd = door}}, got[64];
  epoll_ctl(e, EPOLL_CTL_ADD, door, &w);
  printf("open\n");
  for (;;) {
    int n = epoll_wait(e, got, 64, 20000);
    if (n <= 0) { printf("nobody comes WRONG\n"); return; }
    for (int i = 0; i < n; i++) {
      int s = got[i].data.fd;
      if (s == door) {
        while ((s = accept4(door, 0, 0, SOCK_NONBLOCK)) >= 0) {
          w = (struct epoll_event){EPOLLIN | EPOLLOUT | (edge ? EPOLLET : 0), {.fd = s}};
          if (!edge) w.events = EPOLLIN;
          IS(epoll_ctl(e, EPOLL_CTL_ADD, s, &w), 0);
          if (!c[s]) c[s] = malloc(sizeof *c[s]);
          c[s]->from = c[s]->to = c[s]->ended = 0;
          all++;
          if (++here > most) most = here;
        }
        IS(errno, EAGAIN);
        continue;
      }
      for (int moved = 1; moved;) {
        moved = 0;
        if (!c[s]->ended && c[s]->to < sizeof c[s]->b) {
          long k = read(s, c[s]->b + c[s]->to, sizeof c[s]->b - c[s]->to);
          if (k > 0) c[s]->to += k, moved = 1;
          else if (k == 0 || errno != EAGAIN) c[s]->ended = k == 0 ? 1 : 2;
          if (k == 12 && !memcmp(c[s]->b, "that was all", 12)) { write(s, c[s]->b, 12); printf("%d came, %d at once\n", all, most); return; }
        }
        if (c[s]->ended < 2 && c[s]->from < c[s]->to) {
          long k = write(s, c[s]->b + c[s]->from, c[s]->to - c[s]->from);
          if (k > 0) c[s]->from += k, moved = 1;
          else if (errno != EAGAIN) c[s]->ended = 2;
        }
        if (c[s]->from == c[s]->to) c[s]->from = c[s]->to = 0;
      }
      if (!edge) {
        w = (struct epoll_event){(c[s]->to < sizeof c[s]->b && !c[s]->ended ? EPOLLIN : 0) | (c[s]->to ? EPOLLOUT : 0), {.fd = s}};
        epoll_ctl(e, EPOLL_CTL_MOD, s, &w);
      }
      if (c[s]->ended == 2 || c[s]->ended && !c[s]->to) close(s), here--;
    }
  }
}

static void fast(int mb) {
  static char b[1 << 20];
  char ask[30];
  int s = to(house, 19);
  long n = 0, all = (long)mb << 20, k;
  write(s, ask, sprintf(ask, "%ld", all));
  double since = now();
  while ((k = read(s, b, sizeof b)) > 0) n += k;
  IS(n, all);
  printf("reads %.0f MB/s", mb / (now() - since));
  s = to(house, 20);
  since = now();
  for (n = 0; n < all; n += k) if ((k = write(s, b, sizeof b)) <= 0) { IS(k, 1); break; }
  shutdown(s, SHUT_WR);
  k = read(s, b, 30);
  b[k > 0 ? k : 0] = 0;
  IS(atol(b), all);
  printf(", writes %.0f MB/s\n", mb / (now() - since));
}

static void *patience(void *x) { sleep(100); printf("net: stands still at line %d WRONG\n", line); _exit(1); }

int main(int count, char **words) {
  setvbuf(stdout, 0, _IOLBF, 0);
  signal(SIGPIPE, SIG_IGN);
  pthread_t t;
  pthread_create(&t, 0, patience, 0);
  char *what = count > 1 ? words[1] : "";
  if (!strcmp(what, "inside")) inside(), watched(), signals(), hog();
  else if (!strcmp(what, "heavy")) heavy();
  else {
    wait_for_address();
    if (!strcmp(what, "outside")) outside(), about();
    if (!strcmp(what, "slow")) slow();
    if (!strcmp(what, "serves")) serves(count > 2);
    if (!strcmp(what, "fast")) fast(count > 2 ? atoi(words[2]) : 100);
  }
  printf("net %s: %s\n", what, wrong ? "WRONG" : "fine");
  return wrong != 0;
}
