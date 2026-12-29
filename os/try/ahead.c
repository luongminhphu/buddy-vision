// On the processor of a Pi 5 a program may read ahead of its own unfinished writes, as under Linux: at its start, in a
// handler, after it, and in a thread. The register does not exist on the processor of a Pi 4.
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
static unsigned long ahead(void) { unsigned long x; __asm__("mrs %0, s3_3_c4_c2_6" : "=r"(x)); return x; }
static volatile unsigned long in_handler;
static void handler(int s) { in_handler = ahead(); }
static void *thread(void *x) { *(unsigned long *)x = ahead(); return 0; }
int main(void) {
  unsigned long first = ahead(), after, in_thread = 0;
  pthread_t t;
  signal(SIGUSR1, handler), raise(SIGUSR1), after = ahead();
  pthread_create(&t, 0, thread, &in_thread), pthread_join(t, 0);
  printf("ahead: %lx %lx %lx %lx\n", first, in_handler, after, in_thread);
  return 0;
}
