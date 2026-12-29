/* Asks the kernel for random things with random answers to where, how much and how. Whatever happens to this program, the
   kernel and the others must go on. */
#define _GNU_SOURCE
#include <pthread.h>
#include <signal.h>
#include <spawn.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/mman.h>
#include <sys/random.h>
#include <sys/wait.h>
#include <unistd.h>
static __thread uint64_t x;
static uint64_t r(void) { x ^= x << 13; x ^= x >> 7; return x ^= x << 17; }
static void *ask(void *);
/* fuzz <children> [<one page in so many is refused>] */
int main(int count, char **words) {
  if (count > 1 && atoi(words[1])) { /* starts itself so many times */
    int well = 0;
    for (int i = 0; i < atoi(words[1]); i++) {
      char *w[] = {"fuzz", "0", count > 2 ? words[2] : "0", 0};
      int id, how;
      if (posix_spawn(&id, "/fuzz", 0, 0, w, 0) ) return printf("no child\n"), 1;
      int waited = 0;
      while (waitpid(id, &how, WNOHANG) == 0) { /* one that waits for ever is stopped */
        usleep(5000);
        if (++waited == 100) kill(id, 9);
      }
      well += how == 0;
    }
    printf("%d children, %d went to their end\n", atoi(words[1]), well);
    return 0;
  }
  pthread_t other;
  if (count > 2 && atoi(words[2])) syscall(9000, atol(words[2])); /* only the kernel for trying knows it */
  pthread_create(&other, 0, ask, 0); /* two at once in the same memory */
  ask(0);
  return 0;
}
static void *ask(void *none) {
  static const short calls[] = {17,19,20,21,22,23,24,25,48,56,57,59,62,63,64,65,66,67,73,78,79,80,96,98,99,101,113,114,115,
    123,124,129,130,131,132,134,135,139,160,172,173,178,214,215,216,220,221,222,226,233,260,261,278,291,439,999};
  static char room[1 << 16];
  getrandom(&x, 8, 0);
  x |= 1;
  char *more = mmap(0, 1 << 20, 3, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
  for (long i = 0; i < 100000; i++) {
    uint64_t a[6];
    for (int k = 0; k < 6; k++) switch (r() % 12) {
      case 0: a[k] = 0; break;
      case 1: a[k] = r() % 8; break;
      case 2: a[k] = r() % 300; break;
      case 3: a[k] = 1ul << r() % 64; break;
      case 4: a[k] = -(r() % 5000); break;
      case 5: a[k] = (uint64_t)room + r() % sizeof room; break;
      case 6: a[k] = (uint64_t)more + (r() % 260 << 12); break;
      case 7: a[k] = 0x7ffffff000 - (r() % 4 << 12); break;
      case 8: a[k] = 0xffffff8040100000 + r() % 65536; break;
      case 9: a[k] = r(); break;
      case 10: a[k] = r() % 64 << 12; break;
      case 11: a[k] = (uint64_t)room & ~4095ul; break;
    }
    int n = calls[r() % (sizeof calls / 2)];
    if (n == 57 && a[0] < 3 || n == 24 && a[1] < 3) continue;       /* keeps its voice */
    if (n == 64 || n == 66) a[0] = 3 + a[0] % 60;                   /* and does not shout */
    if (n == 73 && !a[2] || n == 22 && (int)a[3] < 0) a[2] = a[3] = (uint64_t)room; /* does not wait for ever */
    if ((n == 139 || n == 93 || n >= 129 && n <= 131 || n >= 214 && n <= 226) && r() % 200) continue;
    if (n == 22 || n == 63 || n == 65 || n == 73 || n == 101 || n == 115 || n == 98 && a[1] % 2 == 0 || n == 260) if (r() % 50) continue;
    for (int k = 0; k < 16; k++) ((uint64_t *)room)[r() % (sizeof room / 8)] = r() % 3 ? r() % 100 : r();
    long got = syscall(n, a[0], a[1], a[2], a[3], a[4], a[5]);
    if (n == 220 && got == 0) _exit(0);
  }
  return 0;
}
