/* Asks the kernel that try.sh breaks on purpose to make a mistake of its own (see kernel/src/trying.rs). */
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
int main(int c, char **v) {
  static int mine = 42;
  setvbuf(stdout, 0, _IONBF, 0);
  printf("asked for %s\n", v[1]);
  usleep(50000);
  printf("it went on: %ld\n", syscall(9000 + atoi(v[1]), &mine));
  return 0;
}
