// Says a random number, which must be another one at every start.
#include <stdio.h>
#include <sys/random.h>
int main(void) {
  unsigned long x[2];
  getrandom(x, sizeof x, 0);
  printf("random: %016lx%016lx\n", x[0], x[1]);
  return 0;
}
