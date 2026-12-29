// Checks how programs wait for one another: each test prints "right", or what was wrong.
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/eventfd.h>
#include <sys/mman.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <linux/futex.h>
#include <time.h>
#include <unistd.h>

#define MUST(x) if (!(x)) { printf("wrong: %s, line %d, error %d\n", #x, __LINE__, errno); _exit(1); }
static int p[2], q[2], e, list;
static void nap(long us) { struct timespec t = {us / 1000000, us % 1000000 * 1000}; nanosleep(&t, 0); }
static long now(void) { struct timespec t; clock_gettime(CLOCK_MONOTONIC, &t); return t.tv_sec * 1000000000l + t.tv_nsec; }
static void *start(void *(*f)(void *), void *a) { pthread_t t; MUST(!pthread_create(&t, 0, f, a)); return (void *)t; }
static void *end(void *t) { void *r; pthread_join((pthread_t)t, &r); return r; }

enum { MUCH = 1 << 20 };
static void *writes_much(void *a) { char *b = malloc(MUCH); for (int i = 0; i < MUCH; i++) b[i] = i * 7; return (void *)write(p[1], b, MUCH); }
static void *polls(void *a) { struct pollfd f[2] = {{p[0], POLLIN}, {e, POLLIN}}; return (void *)(long)(poll(f, 2, 5000) == 1 && f[1].revents == POLLIN); }
static void *waits(void *a) { struct epoll_event v; return (void *)(long)(epoll_wait(list, &v, 1, 5000) == 1 ? v.data.u32 : 0); }
static void *reads(void *a) { long x = 0; return (void *)(read(*(int *)a, &x, 8) == 8 ? x : -1); }
static void heard(int s) { char b[8] = "handled"; write(q[1], b, 8); }
static void *small(void *a) { char b[100]; memset(b, *(char *)a, 100); for (int i = 0; i < 5000; i++) MUST(write(p[1], b, 100) == 100); return 0; }
static void *waits_long(void *a) { struct epoll_event v; return (void *)(long)(epoll_wait(list, &v, 1, 5000) == -1 ? errno : 0); }
static void *spin(void *a) { for (volatile long i = 0;; i++); }

int main(int n, char **v) {
  setvbuf(stdout, 0, _IONBF, 0);
  static char b[MUCH], c[MUCH];
  long x, one = 1;
  MUST(!pipe(p) && !pipe(q));
  e = eventfd(0, 0), list = epoll_create1(0);
  struct epoll_event w = {EPOLLIN, {.u32 = 42}};

  // A write that waits comes back when everything is written, and in the right order.
  void *t = start(writes_much, 0);
  for (long at = 0; at < MUCH;) { long k = read(p[0], b + at, 5000 + at % 9000 < MUCH - at ? 5000 + at % 9000 : MUCH - at); MUST(k > 0); at += k; }
  for (int i = 0; i < MUCH; i++) MUST(b[i] == (char)(i * 7));
  MUST(end(t) == (void *)MUCH);

  // Each waiter is woken by its own change, whatever it waits with, also by what is added while it waits.
  void *t1 = start(polls, 0), *t2 = start(waits, 0), *t3 = start(reads, &q[0]);
  nap(20000), x = 7, write(q[1], &x, 8);
  MUST(end(t3) == (void *)7);
  MUST(!epoll_ctl(list, EPOLL_CTL_ADD, q[0], &w));
  nap(20000), write(q[1], &x, 8);
  MUST(end(t2) == (void *)42);
  write(e, &one, 8);
  MUST(end(t1) == (void *)1 && read(q[0], &x, 8) == 8 && read(e, &x, 8) == 8);

  // A signal in the middle of a write that waits: the handler may write too, and the write says how far it came.
  struct sigaction s = {.sa_handler = heard};
  sigaction(SIGUSR1, &s, 0);
  t = start(writes_much, 0);
  MUST(poll(&(struct pollfd){p[0], POLLIN}, 1, 5000) == 1); // it has begun
  nap(50000), pthread_kill((pthread_t)t, SIGUSR1);
  long some = (long)end(t);
  MUST(some > 0 && some < MUCH && read(q[0], c, 8) == 8 && !strcmp(c, "handled"));
  for (long at = 0; at < some;) { long k = read(p[0], b, MUCH); MUST(k > 0); at += k; MUST(at <= some); }

  // A signal ends a wait for several things.
  t = start(waits_long, 0);
  nap(200000), pthread_kill((pthread_t)t, SIGUSR1);
  MUST(end(t) == (void *)EINTR && read(q[0], c, 8) == 8);
  MUST(epoll_wait(list, &w, 0, 0) == -1 && errno == EINVAL);
  MUST(syscall(SYS_pipe2, 8, 0) == -1 && errno == EFAULT);
  int next = dup(0), after = open("/waits", O_RDONLY);
  MUST(after == next + 1 && !close(next) && !close(after)); // the ends of that pipe are not left open

  // Short writes of several threads never mix.
  t1 = start(small, "a"), t2 = start(small, "b"), t3 = start(small, "c");
  for (int i = 0; i < 15000; i++) {
    for (long at = 0; at < 100;) { long k = read(p[0], b + at, 100 - at); MUST(k > 0); at += k; }
    for (int j = 1; j < 100; j++) MUST(b[j] == b[0]);
  }
  end(t1), end(t2), end(t3);

  // A wait that is over at once has the right answer.
  int word = 0;
  for (int i = 0; i < 1000; i++) {
    struct timespec y = {0, 1 + i % 200};
    MUST(!syscall(SYS_nanosleep, &y, 0));
    MUST(syscall(SYS_futex, &word, FUTEX_WAIT, 0, &y) == -1 && errno == ETIMEDOUT);
  }

  // A large piece of memory goes in many visits, and all of it goes. Its neighbours stay.
  char *m = mmap(0, 300 << 20, 3, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
  for (long i = 0; i < 300 << 20; i += 4096) m[i] = 1;
  MUST(!madvise(m + (50 << 20), 100 << 20, MADV_DONTNEED));
  for (long i = 0; i < 300 << 20; i += 4096) MUST(m[i] == (i < 50 << 20 || i >= 150 << 20));
  MUST(!munmap(m + 4096, (300 << 20) - 8192) && m[0] == 1 && m[(300 << 20) - 4096] == 1);
  int f = open("/waits", O_RDONLY);
  MUST(read(f, c, 8) == 8);
  for (int k = 0; k < 3; k++) MUST(write(q[1], m + (long[]){4096, 150 << 20, (300 << 20) - 8192}[k], 1) == -1 && errno == EFAULT);

  // A page of a file that may not be read cannot be read, until it may.
  char *h = mmap(0, 4096, PROT_NONE, MAP_PRIVATE, f, 0);
  MUST(h != MAP_FAILED && write(q[1], h, 1) == -1 && errno == EFAULT);
  MUST(!mprotect(h, 4096, PROT_READ) && !memcmp(h, c, 8));

  // The clock that programs read themselves agrees with the kernel's.
  for (int i = 0; i < 10000; i++) {
    struct timespec y;
    long before = now();
    syscall(SYS_clock_gettime, CLOCK_MONOTONIC, &y);
    long between = y.tv_sec * 1000000000l + y.tv_nsec;
    MUST(before <= between && between <= now());
  }

  // Busy threads do not hold up one that sleeps.
  for (int i = 0; i < 8; i++) start(spin, 0);
  long late = 0;
  for (int i = 0; i < 50; i++) { long from = now(); nap(1000); late += now() - from - 1000000; }
  printf("beside 8 busy threads a sleep ends %ld us late\n", late / 50000);
  MUST(late / 50 < 5000000);
  printf("right\n");
  _exit(0);
}
