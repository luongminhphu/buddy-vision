// A call that goes on in several visits unmaps the very code that made it. The mistake that follows must reach the
// program's handler like any other, not be held back for a call that will never finish.
#include <signal.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
static void heard(int s) { write(1, "handled\n", 8); _exit(0); }
int main(void) {
  long size = 64l << 20;
  unsigned code[] = {0xd2801ae8, 0xd4000001, 0xd65f03c0}; // mov x8, #215; svc #0; ret
  char *m = mmap(0, size, 3, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
  for (long i = 0; i < size; i += 4096) m[i] = 1;
  memcpy(m, code, sizeof code);
  mprotect(m, 4096, PROT_READ | PROT_EXEC);
  signal(SIGSEGV, heard);
  ((void (*)(void *, long))m)(m, size);
  write(1, "came back\n", 10);
  return 1;
}
