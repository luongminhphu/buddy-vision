// A program whose last thread ends while another processor, which one of its threads just left waiting, is still busy
// giving back the memory of a large program that ended: the kernel must go on.
#include <pthread.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/wait.h>
#include <unistd.h>
static int p[2], q[2];
static volatile int go;
static void spin(int n) { for (volatile int i = 0; i < n; i++); }
static void *blocks(void *a) { char c; while (!go); spin(atoi(a)); read(q[0], &c, 1); return 0; }
int main(int n, char **v) {
  char c, fd[8], *big[] = {"/space", "big", fd, 0};
  if (!strcmp(v[1], "all")) {
    for (int i = 0; i < 4; i++) {
      char *race[] = {"/space", "race", v[2], v[3], 0};
      pid_t k = vfork();
      if (!k) { execve("/space", race, 0); _exit(9); }
      waitpid(k, 0, 0);
    }
    write(1, "STILL RUNNING\n", 14);
  } else if (!strcmp(v[1], "big")) {
    long size = 1500l << 20;
    char *m = mmap(0, size, 3, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    for (long i = 0; i < size; i += 65536) m[i] = 1;
    write(atoi(v[2]), "x", 1);
  } else {
    pthread_t t;
    pipe(p), pipe(q);
    fd[0] = '0' + p[1], fd[1] = 0;
    pthread_create(&t, 0, blocks, v[2]);
    if (!vfork()) { execve("/space", big, 0); _exit(9); }
    read(p[0], &c, 1);
    go = 1;
    spin(atoi(v[3]));
  }
  return 0;
}
