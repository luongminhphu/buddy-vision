// What goes through a pipe comes out as it went in, whatever its size and wherever it lies: the kernel copies it
// with a routine of its own.
#include <stdio.h>
#include <string.h>
#include <unistd.h>
int main(void) {
  static unsigned char from[9000], to[9000];
  int p[2], bad = 0, tried = 0;
  pipe(p);
  for (int i = 0; i < 9000; i++) from[i] = i * 7 + i / 251;
  for (int size = 0; size < 4400; size += size < 300 ? 1 : 97)
    for (int a = 0; a < 9; a += 1 + (size > 300) * 2)
      for (int b = 0; b < 9; b += 4) {
        memset(to, 0xee, sizeof to);
        if (size && (write(p[1], from + a, size) != size || read(p[0], to + 16 + b, size) != size)) bad++;
        if (memcmp(to + 16 + b, from + a, size)) bad++;
        for (int i = 0; i < 16 + b; i++) bad += to[i] != 0xee;
        for (int i = 16 + b + size; i < 16 + b + size + 80; i++) bad += to[i] != 0xee;
        tried++;
      }
  printf("copies: %d tried, %d wrong\n", tried, bad);
  return 0;
}
