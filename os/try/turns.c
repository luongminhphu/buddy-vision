/* As many threads as processors compute without ever asking the kernel for anything. One more sleeps now and then, and
   computes so much in between that nobody takes it for a quick one. It must still come back soon. */
#include <pthread.h>
#include <stdio.h>
#include <time.h>
#include <unistd.h>
static long now(void) { struct timespec t; clock_gettime(CLOCK_MONOTONIC, &t); return t.tv_sec * 1000000000l + t.tv_nsec; }
static void *spin(void *a) { usleep(1000); for (volatile long i = 0;; i++); }
int main(void) {
  setvbuf(stdout, 0, _IONBF, 0);
  pthread_t t;
  long quick = 0, slow = 0, from;
  for (int i = 0; i < 4; i++) pthread_create(&t, 0, spin, 0);
  usleep(200000); /* by now each has a processor for itself, for as long as nobody else wants it */
  for (int i = 0; i < 300; i++) from = now(), usleep(1000), quick += now() - from - 1000000;
  for (int i = 0; i < 20; i++) {
    for (from = now(); now() - from < 40000000;);
    from = now(), usleep(1000), slow += now() - from - 1000000;
  }
  quick /= 300000, slow /= 20000;
  printf("%s: %ld us late on average, and %ld us when it computes in between\n", quick < 1000 && slow < 5000 ? "soon" : "TOO LATE", quick, slow);
  _exit(0);
}
