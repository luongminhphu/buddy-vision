/* The words for a card that a program drives by itself (lent.rs), said wrongly, in a wrong order, and by programs that are
   stopped in the middle.
     card              each wrong use gets its answer, and the right one works
     card <children>   so many programs say them at random, in two threads, and are ended at any moment */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <signal.h>
#include <spawn.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/eventfd.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/random.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>
#define CARD "/dev/vfio/devices/vfio0"
#define REACH "/dev/iommu"
#define ROOM (8ul << 20)
#define SETTINGS (7ul << 40)
enum { BIND = 0x3b76, ATTACH, REGION = 0x3b6c, CALLS = 0x3b6e, SPACE = 0x3b81, RANGES = 0x3b84, MAP };
struct map { uint32_t size, flags, space, none; uint64_t ours, length, theirs; };
struct ranges { uint32_t size, space, count, none; uint64_t list, grain; };

static int wrong;
#define is(what, wanted) do { errno = 0; long got = (long)(what); if (got == -1) got = -errno; \
  if (got != (long)(wanted)) wrong++, printf("card: WRONG: line %d: %s is %ld\n", __LINE__, #what, got); } while (0)

static int bind_to(int card, int reach) { uint32_t w[] = {16, 0, reach, 0}; return ioctl(card, BIND, w); }
static int attach(int card, int space) { uint32_t w[] = {12, 0, space}; return ioctl(card, ATTACH, w); }
static int calls(int card, int ring) { uint32_t w[] = {24, 0x24, 1, 0, 1, ring}; return ioctl(card, CALLS, w); }
static int map(int reach, void *ours, uint64_t length, uint64_t theirs) {
  struct map m = {40, 7, 1, 0, (uint64_t)ours, length, theirs};
  return ioctl(reach, MAP, &m);
}
static uint64_t where(int reach) {
  uint64_t list[2] = {0};
  struct ranges r = {32, 1, 1, 0, (uint64_t)list};
  is(ioctl(reach, RANGES, &r), 0);
  is(list[1] - list[0], ROOM - 1);
  return list[0];
}
static char *some(size_t size) { return mmap(0, size, 3, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0); }

static void in_turn(void) {
  int card = open(CARD, O_RDWR), reach = open(REACH, O_RDWR), null = open("/dev/null", O_RDWR);
  uint32_t w[10] = {0};
  uint16_t on = 6, seen;
  if (card < 0 || reach < 0) exit((printf("card: WRONG: it does not open\n"), 1));
  is(open(CARD, O_RDWR), -EBUSY);
  is(open(REACH, O_RDWR), -EBUSY);
  /* before it is bound, it does nothing */
  is(attach(card, 1), -EINVAL);
  is(pread(card, w, 4, SETTINGS), -EINVAL);
  is(pwrite(card, &on, 2, SETTINGS + 4), -EINVAL);
  is(mmap(0, 4096, 3, MAP_SHARED, card, 0), -EINVAL);
  is(bind_to(card, null), -EINVAL);
  is(bind_to(card, card), -EINVAL);
  is(bind_to(card, 99), -EBADF);
  is(ioctl(card, BIND, 0), -EFAULT);
  is(ioctl(card, BIND, w), -EINVAL); /* says that it is of no size */
  is(bind_to(card, reach), 0);
  is(bind_to(card, reach), -EINVAL);
  is(attach(card, 2), -ENOENT);
  is(ioctl(card, 0x3b99, w), -ENOTTY);
  is(ioctl(reach, BIND, w), -ENOTTY);
  /* its settings: only one bit of them is for a program, and only when the card is kept to its memory */
  is(pread(card, w, 4, SETTINGS), 4);
  is(w[0], 0x28641e60);
  is(pread(card, w, 4, SETTINGS + 4094), 2);
  is(pread(card, w, 4, SETTINGS + 4096), -EINVAL);
  is(pread(card, w, 4, 0), -EINVAL);
  is(pread(card, (void *)8, 4, SETTINGS), -EFAULT);
  is(read(card, w, 4), -EBADF);
  is(pwrite(card, &on, 2, SETTINGS + 0x10), -EINVAL);
  is(pwrite(card, w, 4, SETTINGS + 4), -EINVAL);
  is(pwrite(card, &on, 2, SETTINGS + 4), 2);
  is(pread(card, &seen, 2, SETTINGS + 4), 2);
  is(seen & 6, 2);
  on = 0;
  is(pwrite(card, &on, 2, SETTINGS + 4), 2);
  is(pread(card, &seen, 2, SETTINGS + 4), 2);
  is(seen & 6, 2); /* it always answers: a question without an answer could stop a real machine */
  is(attach(card, 1), 0);
  on = 0xffff;
  is(pwrite(card, &on, 2, SETTINGS + 4), 2);
  is(pread(card, &seen, 2, SETTINGS + 4), 2);
  is(seen & 0x7f7 & ~1, 6);
  /* its registers */
  uint32_t region[8] = {32, 0, 0};
  is(ioctl(card, REGION, region), 0);
  size_t size = region[4];
  is(size >= 4096, 1);
  is(mmap(0, size + 4096, 3, MAP_SHARED, card, 0), -EINVAL);
  is(mmap(0, 4096, 3, MAP_SHARED, card, size), -EINVAL);
  is(mmap(0, 4096, 3, MAP_SHARED, card, 1ul << 40), -EINVAL); /* the upper half of the first */
  is(mmap(0, 4096, 3, MAP_SHARED, card, SETTINGS), -EINVAL);
  is(mmap(0, 4096, 3, MAP_SHARED, card, 9ul << 40), -EINVAL);
  is(mmap(0, 4096, 5, MAP_SHARED, card, 0), -EINVAL); /* nobody runs them */
  is(mmap(0, 4096, 3, MAP_SHARED, reach, 0), -EINVAL);
  is(mmap(0, 4096, 3, MAP_PRIVATE, card, 0), -ENODEV);
  char *window = mmap(0, 4096, 3, MAP_SHARED, card, 0);
  is(window != MAP_FAILED, 1);
  is(mprotect(window, 4096, 5), -EACCES);
  is(pwrite(1, window, 4, 0), -ESPIPE);
  is(getrandom(window, 8, 0), -EFAULT); /* the kernel itself never touches them */
  region[2] = 9;
  is(ioctl(card, REGION, region), -EINVAL);
  /* the memory that it reaches */
  uint64_t at = where(reach);
  struct ranges none = {32, 1, 0};
  is(ioctl(reach, RANGES, &none), -EMSGSIZE);
  char *ours = some(ROOM), *other = some(1 << 16);
  for (size_t i = 0; i < ROOM; i += 4096) if (i >> 12 & 1) memset(ours + i, i >> 13 | 1, 4096);
  is(map(reach, ours, ROOM, at + 4096), -EINVAL);
  is(map(reach, ours, 4096, at - 4096), -EINVAL);
  is(map(reach, ours, 4096, at + ROOM), -EINVAL);
  is(map(reach, ours, ROOM + 4096, at), -EINVAL);
  is(map(reach, ours, -4096, at), -EINVAL);
  is(map(reach, ours + 1, 4096, at), -EINVAL);
  is(map(reach, ours, 0, at), -EINVAL);
  is(map(reach, (void *)0x10000, 4096, at), -EFAULT);
  is(map(reach, (void *)-ROOM, ROOM, at), -EFAULT);
  is(map(reach, ours, ROOM, at), 0);
  is(map(reach, ours, 4096, at), -EPERM);
  is(map(reach, other, 4096, at + 8192), -EEXIST);
  size_t bad = 0;
  for (size_t i = 0; i < ROOM; i++) bad += ours[i] != (char)(i >> 12 & 1 ? i >> 13 | 1 : 0);
  is(bad, 0); /* what was in it is still there */
  is(mprotect(ours + 8192, 4096, 1), -EACCES);
  is(mremap(ours, ROOM, ROOM * 2, 0), -ENOMEM);
  /* whom it calls */
  is(calls(card, null), -EINVAL);
  is(calls(card, card), -EINVAL);
  int ring = eventfd(0, EFD_NONBLOCK);
  is(calls(card, ring), 0);
  is(calls(card, eventfd(0, 0)), 0);
  close(ring);
  is(calls(card, 99), -EBADF);
  /* it is free only when nobody sees anything of it any more, in whatever order that goes */
  close(reach);
  is(pread(card, w, 4, SETTINGS), -EINVAL);
  is(open(REACH, O_RDWR), -EBUSY);
  close(card);
  is(open(CARD, O_RDWR), -EBUSY);
  munmap(window, 4096);
  is(open(CARD, O_RDWR), -EBUSY);
  is(madvise(ours, 1 << 20, MADV_DONTNEED), 0);
  is(ours[4096], 0); /* its own again */
  munmap(ours, ROOM - 4096);
  is(open(CARD, O_RDWR), -EBUSY);
  is(open(REACH, O_RDWR), -EBUSY);
  munmap(ours + ROOM - 4096, 4096);
  is((reach = open(REACH, O_RDWR)) > 0, 1);
  is(map(reach, other, 1 << 16, at + (1 << 20)), 0);
  is(map(reach, ours = some(2 << 20), 2 << 20, at), -EEXIST);
  is(mprotect(ours, 4096, 1), 0); /* all or nothing: none of it went to the card */
  is((card = open(CARD, O_RDWR)) > 0, 1); /* this order is right too */
  is(bind_to(card, reach), 0);
  close(card);
  close(reach);
  is(open(REACH, O_RDWR), -EBUSY);
  munmap(other, 1 << 16);
  /* the other order is as good */
  is((reach = open(REACH, O_RDWR)) > 0, 1);
  is((card = open(CARD, O_RDWR)) > 0, 1);
  is(bind_to(card, reach), 0);
  close(card), close(reach);
}

/* A program whose card does not answer ends, and nobody else. Only the kernel for trying can be told that. */
static int silent(void) {
  int id, how;
  char *w[] = {"card", "holds", 0};
  if (syscall(9010) != 0) return printf("card: %s\n", errno == ENOSYS ? "not asked" : "WRONG: somebody was ended"), errno != ENOSYS;
  if (posix_spawn(&id, "/card", 0, 0, w, 0)) return printf("card: no child\n"), 1;
  usleep(300000);
  is(syscall(9010), 1);
  waitpid(id, &how, 0);
  is(how, 7);
  usleep(100000);
  is(syscall(9010), 0);
  in_turn();
  return printf(wrong ? "card: %d WRONG\n" : "card: fine after it was silent\n", wrong), !!wrong;
}
/* It is pulled out of its slot, and put back: the machine goes on, and whoever wants it then gets it as good as new. */
static uint64_t ms(void) { struct timespec t; clock_gettime(CLOCK_MONOTONIC, &t); return t.tv_sec * 1000ul + t.tv_nsec / 1000000; }
static int pulled(void) {
  uint32_t w = 0;
  int card = open(CARD, O_RDWR), reach = open(REACH, O_RDWR);
  is(bind_to(card, reach), 0);
  is(syscall(9011, 1), 0);
  is(pread(card, &w, 4, SETTINGS), 4);
  is(w, 0xffffffff);
  /* the kernel asked it as well, and hears late that nobody answered: when all sleep, and when a program runs */
  is(syscall(9013), 0);
  usleep(50000);
  is(syscall(9014), 1); /* or it would wake the processor again and again */
  is(syscall(9012), 0);
  usleep(50000);
  close(card), close(reach);
  uint64_t since = ms();
  is(open(CARD, O_RDWR), -ENOENT); /* only after it has looked for one */
  since = ms() - since;
  is(since >= 190 && since < 1000, 1);
  is(open(REACH, O_RDWR), -ENOENT);
  is(syscall(9011, 0), 0);
  is(open(CARD, O_RDWR), -ENOENT);
  usleep(1100000);
  in_turn();
  /* out for a moment while nobody has it */
  usleep(1200000);
  is(syscall(9015), 0);
  card = open(CARD, O_RDWR), reach = open(REACH, O_RDWR);
  is(bind_to(card, reach), 0);
  is(pread(card, &w, 4, SETTINGS + 0x10), 4);
  is(w >> 4 != 0, 1); /* its first window has a place again */
  close(card), close(reach);
  return printf(wrong ? "card: %d WRONG\n" : "card: fine after it was pulled\n", wrong), !!wrong;
}

/* It ends when it has just told a card something that is out by now: the machine hears that later than all else. */
static void late(void) {
  int card = open(CARD, O_RDWR), reach = open(REACH, O_RDWR);
  is(bind_to(card, reach), 0);
  is(mmap(0, 4096, 3, MAP_SHARED, card, 0) != MAP_FAILED, 1);
  is(syscall(9011, 1), 0);
  is(syscall(9013), 0);
  if (!wrong) printf("card: out, and late\n");
  _exit(0);
}

static void holds(void) {
  int card = open(CARD, O_RDWR), reach = open(REACH, O_RDWR);
  is(bind_to(card, reach), 0);
  is(mmap(0, 4096, 3, MAP_SHARED, card, 0) != MAP_FAILED, 1);
  close(card), close(reach);
  for (;;) pause();
}

static __thread uint64_t x;
static uint64_t r(void) { x ^= x << 13; x ^= x >> 7; return x ^= x << 17; }
static char *shared;
static void *at_random(void *none) {
  static uint32_t w[16];
  getrandom(&x, 8, 0);
  x |= 1;
  for (int i = 0; i < 20000; i++) {
    int a = 3 + r() % 8, b = 3 + r() % 8;
    uint64_t at = r() % 64 ? r() % 2100 << 12 : r(), size = r() % 3 ? (1 + r() % 300) << 12 : ROOM;
    char *ours = shared + (r() % 2100 << 12);
    switch (r() % 20) {
      case 0: case 1: open(CARD, O_RDWR); break;
      case 2: case 3: open(REACH, O_RDWR); break;
      case 4: if (r() % 4 == 0) close(a); else if (r() % 200 == 0) syscall(9011, 1), usleep(r() % 3000), syscall(9011, 0); break;
      case 5: case 6: bind_to(a, b); break;
      case 7: attach(a, 1); break;
      case 8: calls(a, b); break;
      case 9: eventfd(0, EFD_NONBLOCK); break;
      case 10: case 11: { uint64_t l[2] = {0}; struct ranges q = {32, 1, 1, 0, (uint64_t)l}; ioctl(a, RANGES, &q); map(a, ours, size, l[0] + at); break; }
      case 12: munmap(ours, size); break;
      case 13: mmap(ours, size, 3, MAP_PRIVATE | MAP_ANONYMOUS | MAP_FIXED, -1, 0); break;
      case 14: { char *p = mmap(0, 4096 << r() % 3, 1 + r() % 3, MAP_SHARED, a, r() % 5 << 40 | r() % 4 << 12); if (p != MAP_FAILED && r() % 2) munmap(p, 4096); break; }
      case 15: madvise(ours, size, MADV_DONTNEED); break;
      case 16: { uint16_t n = r(); pwrite(a, &n, 2, SETTINGS + 4); pread(a, w, r() % 64, SETTINGS + r() % 4096); break; }
      case 17: { char *p = mremap(ours, size, size + (r() % 9 << 12), MREMAP_MAYMOVE); if (p != MAP_FAILED && r() % 2) munmap(p, size); break; }
      case 18: mprotect(ours, size, r() % 4); break;
      case 19: for (int k = 0; k < 10; k++) w[k] = r() % 50; w[0] = 40; ioctl(a, 0x3b60 + r() % 48, w); break;
    }
    getrandom(shared + (r() % 2100 << 12), 100, 0); /* the kernel writes to it */
  }
  return 0;
}

int main(int count, char **v) {
  setvbuf(stdout, 0, _IOLBF, 0);
  if (count == 1) {
    in_turn();
    in_turn();
    return printf(wrong ? "card: %d WRONG\n" : "card: as it should be\n", wrong), !!wrong;
  }
  if (!strcmp(v[1], "silent")) return silent();
  if (!strcmp(v[1], "pulled")) return pulled();
  if (!strcmp(v[1], "late")) late();
  if (!strcmp(v[1], "sleeps")) return usleep(1500000), printf("card: the other one lives on\n"), 0;
  if (!strcmp(v[1], "holds")) holds();
  if (!strcmp(v[1], "random")) {
    pthread_t t;
    shared = some(2400 << 12);
    pthread_create(&t, 0, at_random, 0);
    at_random(0);
    return 0;
  }
  for (int i = 0, id, how; i < atoi(v[1]); i++) {
    char *w[] = {"card", "random", 0};
    if (posix_spawn(&id, "/card", 0, 0, w, 0)) return printf("card: no child\n"), 1;
    usleep(105000 + i * 7919 % 150000); /* the slot takes the first 100 ms */
    kill(id, 9);
    waitpid(id, &how, 0);
  }
  syscall(9011, 0);
  usleep(1100000);
  in_turn(); /* after all that it is as good as new */
  return printf(wrong ? "card: %d WRONG\n" : "card: as it should be\n", wrong), !!wrong;
}
