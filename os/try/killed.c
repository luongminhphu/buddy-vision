/* Programs that are ended from outside while their threads begin waits that are over at once: a thread of a program that
   ends must not get another turn, or its place goes to someone else while it still stands in the queue. */
#define _GNU_SOURCE
#include <linux/futex.h>
#include <pthread.h>
#include <signal.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>
static int word;
static void *waits(void *a) {
  for (struct timespec t = {0, 1};;) syscall(SYS_futex, &word, FUTEX_WAIT, 0, &t), nanosleep(&t, 0);
}
int main(int n, char **v) {
  if (n == 1) {
    pthread_t t;
    for (int i = 0; i < 5; i++) pthread_create(&t, 0, waits, 0);
    waits(0);
  }
  for (int i = 0; i < atoi(v[1]); i++) {
    char *w[] = {"killed", 0};
    int id, how;
    if (posix_spawn(&id, "/killed", 0, 0, w, 0)) return printf("no child\n"), 1;
    usleep(1000 + i * 37 % 5000);
    kill(id, 9);
    if (waitpid(id, &how, 0) != id || how != 9) return printf("wrong end\n"), 1;
  }
  printf("all killed\n");
  return 0;
}
