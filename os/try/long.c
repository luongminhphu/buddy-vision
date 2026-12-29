// Calls over much memory that must not keep the kernel for long: try.sh reads the longest visit afterwards.
#define _GNU_SOURCE
#include <fcntl.h>
#include <stdlib.h>
#include <sys/mman.h>
#include <unistd.h>
int main(int n, char **v) {
  int how = atoi(v[1]);
  long size = how == 1 ? 8l << 30 : 256l << 20;
  char *m = mmap(0, size, 3, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE, -1, 0);
  for (long i = 0; i < size; i += how == 1 ? 2 << 20 : 65536) m[i] = 1;
  int right = 1;
  if (how == 1) right = !madvise(m, size, MADV_DONTNEED) && !madvise(m, size, MADV_DONTNEED) && !m[0]; // the second finds only empty tables
  if (how == 2) right = !mprotect(m, size, PROT_READ) && m[size - 65536] == 1 && !mprotect(m, size, 3) && (m[size - 1] = 2);
  if (how == 3) right = mmap(m, size, 3, MAP_PRIVATE | MAP_ANONYMOUS | MAP_FIXED, -1, 0) == m && !m[0] && !m[size - 65536];
  if (how == 4) right = mremap(m, size, 4096, 0) == m && m[0] == 1 && !munmap(m + 4096, size - 4096);
  if (how == 5) right = (m = mremap(m, size, size * 2, MREMAP_MAYMOVE)) != MAP_FAILED && m[size - 65536] == 1;
  if (how == 6) { /* a large file, seen through a map: names itself, and the kernel ends the program if a page is missing */
    int f = open("/many", O_RDONLY);
    long all = lseek(f, 0, SEEK_END), sum = 0;
    unsigned char *file = mmap(0, all, PROT_READ, MAP_PRIVATE, f, 0);
    for (long i = 0; i < all; i += 4096) sum += file[i] == (i >> 12) % 251;
    right = file != MAP_FAILED && sum == all >> 12;
  }
  write(1, right ? "fine\n" : "WRONG\n", right ? 5 : 6);
  return 0;
}
