// One program leaves threads waiting for words in memory that it then gives back. Another program that gets those
// pages must still wake all of its own waiters: a wake-up is never taken by a stranger.
#include <linux/futex.h>
#include <pthread.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/syscall.h>
#include <time.h>
#include <unistd.h>
enum { OLD = 8, NEW = 64 };
static volatile int woke[NEW];
static char *m;
static void nap(long ms) { struct timespec t = {ms / 1000, ms % 1000 * 1000000}; nanosleep(&t, 0); }
static void *waits(void *a) { long i = (long)a; syscall(SYS_futex, m + i * 4096, FUTEX_WAIT, 0, 0); woke[i] = 1; return 0; }
int main(int n, char **v) {
  pthread_t t;
  if (n > 1) { // the stranger
    m = mmap(0, OLD * 4096, 3, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    for (long i = 0; i < OLD; i++) m[i * 4096 + 8] = 1, pthread_create(&t, 0, waits, (void *)i);
    nap(100), munmap(m, OLD * 4096), nap(100000);
  }
  char *args[] = {"/words", "old", 0};
  if (!vfork()) { execve("/words", args, 0); _exit(9); }
  nap(300);
  m = mmap(0, NEW * 4096, 3, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
  for (long i = 0; i < NEW; i++) m[i * 4096 + 8] = 1, pthread_create(&t, 0, waits, (void *)i);
  nap(200);
  for (long i = 0; i < NEW; i++) syscall(SYS_futex, m + i * 4096, FUTEX_WAKE, 1);
  nap(200);
  int all = 0;
  for (int i = 0; i < NEW; i++) all += woke[i];
  write(1, all == NEW ? "all woke\n" : "SOME STILL WAIT\n", all == NEW ? 9 : 16);
  _exit(0);
}
