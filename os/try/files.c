// Files on the memory card: what Linux promises about them, and that they are as they were after a cut of the power.
//   files                 tries everything once
//   files torture <seed>  writes for ever; what it says is kept must be there the next time
//   files look            says whether it is
//   files fail            with a card that fails, which only the kernel for trying can do; the card is of no use then
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/statfs.h>
#include <sys/uio.h>
#include <time.h>
#include <unistd.h>

static int bad;
#define must(x) do { errno = 0; if (!(x)) { printf("wrong at line %d: %s, errno %d\n", __LINE__, #x, errno); bad++; } } while (0)
#define fails(x, why) do { errno = 0; long got = (long)(x); if (got != -1 || errno != why) { printf("wrong at line %d: %s is %ld, errno %d\n", __LINE__, #x, got, errno); bad++; } } while (0)

static double now(void) {
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    return t.tv_sec * 1e3 + t.tv_nsec / 1e6;
}

static unsigned char byte(unsigned file, unsigned long at) {
    unsigned x = (file * 2654435761u) ^ (unsigned)(at / 7) * 40503u;
    return x >> 13;
}

static void fill(unsigned char *b, unsigned file, unsigned long at, size_t n) {
    for (size_t i = 0; i < n; i++) b[i] = byte(file, at + i);
}

static int count(const char *folder) {
    DIR *d = opendir(folder);
    int n = 0;
    if (!d) return -1;
    for (struct dirent *e; (e = readdir(d));) n += e->d_name[0] != '.';
    closedir(d);
    return n;
}

static void clear(int in) {
    DIR *d = fdopendir(in);
    for (struct dirent *e; (e = readdir(d));) {
        if (!strcmp(e->d_name, ".") || !strcmp(e->d_name, "..")) continue;
        if (e->d_type == DT_DIR) {
            clear(openat(dirfd(d), e->d_name, O_RDONLY | O_DIRECTORY));
            must(!unlinkat(dirfd(d), e->d_name, AT_REMOVEDIR));
        } else must(!unlinkat(dirfd(d), e->d_name, 0));
    }
    closedir(d);
}

static unsigned char a[3 << 20], b[3 << 20];

static void *beside(void *x) {
    unsigned me = (long)x;
    char name[64];
    for (int i = 0; i < 60; i++) {
        sprintf(name, "/t/beside%u-%d", me, i % 5);
        unsigned char b[9000], c[9000];
        fill(b, me * 1000 + i, 0, sizeof b);
        int f = open(name, O_CREAT | O_RDWR | O_TRUNC, 0644);
        must(f >= 0 && write(f, b, sizeof b) == sizeof b);
        if (i % 3 == 0) must(!fsync(f));
        must(pread(f, c, sizeof c, 0) == sizeof c && !memcmp(b, c, sizeof b));
        close(f);
        if (i % 7 == 0) must(!unlink(name));
    }
    return 0;
}

static void *waits(void *f) {
    fails(fsync((long)f), EIO);
    return 0;
}

static void once(void) {
    struct stat s;
    char name[200];
    must(!mkdir("/t", 0755));
    fails(mkdir("/t", 0755), EEXIST);
    fails(open("/t/none", O_RDONLY), ENOENT);
    fails(open("/none/x", O_CREAT | O_WRONLY, 0644), ENOENT);
    int f = open("/t/one", O_CREAT | O_EXCL | O_RDWR, 0666);
    must(f >= 0);
    fails(open("/t/one", O_CREAT | O_EXCL | O_RDWR, 0666), EEXIST);
    must(write(f, "hello", 5) == 5 && lseek(f, 0, SEEK_CUR) == 5);
    must(!fstat(f, &s) && s.st_size == 5 && s.st_mode == (S_IFREG | 0644) && s.st_nlink == 1);
    must(pwrite(f, "J", 1, 0) == 1 && pread(f, b, 10, 0) == 5 && !memcmp(b, "Jello", 5));
    must(read(f, b, 10) == 0 && lseek(f, 1, SEEK_SET) == 1 && read(f, b, 2) == 2 && !memcmp(b, "el", 2));
    fails(open("/t/one/x", O_RDONLY), ENOTDIR);
    fails(open("/t", O_WRONLY), EISDIR);
    fails(read(open("/t", O_RDONLY), b, 1), EISDIR);
    int r = open("/t/one", O_RDONLY);
    fails(write(r, "x", 1), EBADF);
    // Behind the end: what was cut off never comes back, and a hole is zeros.
    must(!ftruncate(f, 2) && !ftruncate(f, 9000) && pread(r, b, 9000, 0) == 9000 && b[1] == 'e' && !b[2] && !b[4] && !b[8999]);
    must(pwrite(f, "end", 3, 100000) == 3 && !fstat(r, &s) && s.st_size == 100003);
    must(pread(r, b, 200000, 50000) == 50003 && !b[0] && b[50000] == 'e');
    close(r);
    int p = open("/t/one", O_WRONLY | O_APPEND);
    must(write(p, "more", 4) == 4 && pread(f, b, 10, 100000) == 7 && !memcmp(b, "endmore", 7));
    fails(read(p, b, 1), EBADF);
    close(p);
    must(!fsync(f) && !fdatasync(f));
    // A file without a name lives as long as somebody has it.
    must(!unlink("/t/one") && pread(f, b, 3, 100000) == 3 && !fstat(f, &s) && s.st_nlink == 0);
    must(write(f, "still", 5) == 5 && !fsync(f));
    close(f);
    fails(stat("/t/one", &s), ENOENT);
    // Large, and back from the card.
    f = open("/t/large", O_CREAT | O_RDWR, 0600);
    fill(a, 1, 0, sizeof a);
    double begin = now();
    must(write(f, a, sizeof a) == sizeof a);
    double written = now();
    must(!fsync(f));
    double synced = now();
    must(pread(f, b, 1 << 18, 1 << 20) == 1 << 18 && !memcmp(b, a + (1 << 20), 1 << 18));
    struct iovec v[2] = {{b, 5000}, {b + 5000, 3000}};
    must(preadv(f, v, 2, 77) == 8000 && !memcmp(b, a + 77, 8000));
    printf("3 MB: written in %.1f ms, kept in %.1f ms\n", written - begin, synced - written);
    close(f);
    // Another one's place: the old one or the new one.
    f = open("/t/new", O_CREAT | O_WRONLY, 0644);
    must(write(f, "new", 3) == 3 && !rename("/t/new", "/t/large"));
    close(f);
    f = open("/t/large", O_RDONLY);
    must(read(f, b, 10) == 3 && !memcmp(b, "new", 3));
    close(f);
    fails(stat("/t/new", &s), ENOENT);
    must(!mkdir("/t/in", 0700) && !mkdir("/t/in/deep", 0700));
    fails(rename("/t/in", "/t/in/deep/x"), EINVAL);
    fails(rename("/t/large", "/t/in"), EISDIR);
    fails(rename("/t/in", "/t/large"), ENOTDIR);
    fails(rmdir("/t/in"), ENOTEMPTY);
    fails(unlink("/t/in"), EISDIR);
    fails(rmdir("/t/large"), ENOTDIR);
    must(!rename("/t/large", "/t/in/deep/large") && !stat("/t/./in/../in/deep/large", &s) && s.st_size == 3);
    must(!chmod("/t/in/deep/large", 0400) && !stat("/t/in/deep/large", &s) && s.st_mode == (S_IFREG | 0400));
    // A folder, listed while it is emptied.
    for (int i = 0; i < 200; i++) {
        sprintf(name, "/t/in/deep/a file with a longer name, number %d", i);
        f = open(name, O_CREAT | O_WRONLY, 0644);
        must(f >= 0 && write(f, name, i % 90) == i % 90);
        close(f);
    }
    must(count("/t/in/deep") == 201 && count("/t/in") == 1);
    clear(open("/t/in", O_RDONLY | O_DIRECTORY));
    must(count("/t/in") == 0 && !rmdir("/t/in"));
    fails(open("/bin/none", O_RDONLY), ENOENT);
    char large[300];
    memset(large, 'n', 299), large[0] = '/', large[299] = 0;
    fails(open(large, O_CREAT | O_WRONLY, 0644), ENAMETOOLONG);
    // Several at once.
    pthread_t all[6];
    for (long i = 0; i < 6; i++) pthread_create(all + i, 0, beside, (void *)(i + 1));
    for (int i = 0; i < 6; i++) pthread_join(all[i], 0);
    // Waiting for the card costs this much, one at a time.
    f = open("/t/log", O_CREAT | O_WRONLY | O_APPEND, 0644);
    begin = now();
    for (int i = 0; i < 200; i++) must(write(f, a, 100) == 100 && !fdatasync(f));
    printf("one kept line: %.2f ms\n", (now() - begin) / 200);
    close(f);
    // Bad addresses do nobody harm.
    f = open("/t/log", O_RDWR);
    fails(write(f, (void *)16, 100), EFAULT);
    fails(read(f, (void *)16, 100), EFAULT);
    must(write(f, a, 0) == 0);
    close(f);
    struct statfs t;
    must(!statfs("/t", &t) && t.f_bfree < t.f_blocks);
    long before = t.f_bfree;
    // Until it is full, and then there is room again.
    f = open("/t/full", O_CREAT | O_WRONLY, 0644);
    long n = 0, k;
    begin = now();
    while ((k = write(f, a, 1 << 20)) > 0) n += k;
    k = errno;
    must(k == ENOSPC);
    double took = now() - begin;
    must(!fsync(f));
    printf("full after %ld MB, %.0f MB/s\n", n >> 20, n / 1048.576 / took);
    must(n / 4096 > before * 9 / 10);
    must(pwrite(f, "over", 4, 5000) == 4 && !fsync(f)); // what is there can be written over
    close(f);
    f = open("/t/full", O_RDONLY);
    long at = 0;
    begin = now();
    while ((k = read(f, b, 1 << 18)) > 0) {
        for (long i = 0; i < k; i++) {
            long whole = (at + i) % (1 << 20);
            if (b[i] != a[whole] && !(at + i >= 5000 && at + i < 5004)) { printf("wrong at %ld of the large file\n", at + i); bad++; goto out; }
        }
        at += k;
    }
out:
    took = now() - begin;
    must(at == n);
    printf("read again, %.0f MB/s\n", n / 1048.576 / took);
    close(f);
    must(!unlink("/t/full"));
    sync();
    must(!statfs("/t", &t) && t.f_bfree >= before);
    // As many pieces as there can be, then files are cut while some of them have no place yet.
    int small[100];
    for (int i = 0; i < 100; i++) {
        sprintf(name, "/t/small%d", i);
        must((small[i] = open(name, O_CREAT | O_RDWR, 0644)) >= 0 && write(small[i], a, 12288) == 12288);
    }
    sync();
    f = open("/t/holes", O_CREAT | O_RDWR, 0644);
    n = 0;
    while (n < 100000 && pwrite(f, a, 4096, n * 8192) == 4096) n++;
    k = errno;
    if (n < 100000) must(k == ENOSPC);
    long most = n;
    must(!ftruncate(f, 0));
    sync();
    for (n = 0; n < most - 6; n++) must(pwrite(f, a, 4096, n * 8192) == 4096);
    for (int i = 0; i < 100; i++) must(!ftruncate(small[i], 4096 + i));
    sync();
    must(!fsync(f) && pread(f, b, 4096, (n - 1) * 8192) == 4096 && !memcmp(a, b, 4096));
    for (int i = 0; i < 100; i++) must(pread(small[i], b, 9000, 0) == 4096 + i && !memcmp(a, b, 4096 + i));
    for (int i = 0; i < 100; i++) close(small[i]);
    printf("%ld pieces in one file\n", n);
    close(f);
    must(!unlink("/t/holes"));
    sync();
    f = open("/t/again", O_CREAT | O_WRONLY, 0644);
    must(write(f, a, 1 << 20) == 1 << 20);
    close(f);
    clear(open("/t", O_RDONLY | O_DIRECTORY));
    must(!rmdir("/t"));
    puts(bad ? "NOT AS IT SHOULD BE" : "files: all fine");
}

// Each line of the diary is kept before it is said. A file of a turn takes the last one's place.
struct Turn { unsigned turn, size; };

static void torture(unsigned seed) {
    mkdir("/keep", 0755);
    unsigned turn = 0;
    struct Turn old = {0, 0};
    int f = open("/keep/now", O_RDONLY);
    if (f >= 0) { must(read(f, &old, sizeof old) == sizeof old); close(f); }
    turn = old.turn;
    srand(seed);
    for (;;) {
        turn++;
        struct Turn t = {turn, 8 + rand() % (rand() % 4 ? 20000 : 1500000)};
        memcpy(a, &t, 8);
        fill(a + 8, turn, 8, t.size - 8);
        f = open("/keep/next", O_CREAT | O_TRUNC | O_WRONLY, 0644);
        must(write(f, a, t.size) == t.size);
        if (rand() % 2) must(!fsync(f)); // else rename does it
        close(f);
        must(!rename("/keep/next", "/keep/now"));
        int d = open("/keep/diary", O_CREAT | O_WRONLY | O_APPEND, 0644);
        must(write(d, &turn, 4) == 4 && !fsync(d));
        close(d);
        char junk[40];
        sprintf(junk, "/keep/junk%d", rand() % 20);
        f = open(junk, O_CREAT | O_WRONLY | O_TRUNC, 0644);
        must(write(f, a, rand() % 100000) >= 0);
        close(f);
        printf("kept %u\n", turn);
        if (bad) exit(1);
    }
}

static void look(void) {
    struct Turn t = {0, 0};
    struct stat s;
    int f = open("/keep/now", O_RDONLY);
    if (f < 0) { puts("found 0"); return; }
    long n = read(f, b, sizeof b);
    memcpy(&t, b, 8);
    must(n == t.size);
    for (long i = 8; i < n; i++) if (b[i] != byte(t.turn, i)) { printf("turn %u is wrong at %ld\n", t.turn, i); bad++; break; }
    close(f);
    int d = open("/keep/diary", O_RDONLY);
    must(!fstat(d, &s) && s.st_size % 4 == 0);
    unsigned line = 0, last = 0;
    long lines = 0;
    while (read(d, &line, 4) == 4) { must(line == last + 1 || !last); last = line; lines++; if (bad > 5) break; }
    must(t.turn == last || t.turn == last + 1);
    printf(bad ? "NOT AS IT SHOULD BE\n" : "found %u, %ld lines\n", last, lines);
}

static void card_fails(int times) { syscall(9007, times); }

static void failing(void) {
    int f = open("/large", O_CREAT | O_RDWR, 0644);
    fill(a, 1, 0, sizeof a);
    card_fails(3); // the fourth time it works
    must(write(f, a, sizeof a) == sizeof a && !fsync(f));
    // More than the memory for files, so that the start has to come from the card again.
    int g = open("/more", O_CREAT | O_RDWR, 0644);
    for (int i = 0; i < 12; i++) must(write(g, a, sizeof a) == sizeof a && !fsync(g));
    card_fails(3);
    must(pread(f, b, 100000, 0) == 100000 && !memcmp(a, b, 100000));
    card_fails(4); // many pages at once do not work, each alone does
    must(pread(f, b, 100000, 1 << 20) == 100000 && !memcmp(a + (1 << 20), b, 100000));
    card_fails(4);
    fails(pread(f, b, 100, 3 << 19), EIO);
    must(pread(f, b, 100, 3 << 19) == 100 && !memcmp(a + (3 << 19), b, 100)); // asked again, it tries again
    must(pwrite(f, "new", 3, 0) == 3 && !fsync(f));
    // What it does not take ends the keeping, for everyone who waits; what is there can still be read.
    must(pwrite(f, "lost", 4, 0) == 4);
    pthread_t all[6];
    card_fails(4);
    for (long i = 0; i < 6; i++) pthread_create(all + i, 0, waits, (void *)(long)f);
    for (int i = 0; i < 6; i++) pthread_join(all[i], 0);
    card_fails(0);
    fails(write(f, a, 10), EIO);
    fails(open("/other", O_CREAT | O_WRONLY, 0644), EIO);
    fails(rename("/more", "/large"), EIO);
    fails(unlink("/more"), EIO);
    fails(ftruncate(g, 0), EIO);
    must(pread(f, b, 100000, 2 << 20) == 100000 && !memcmp(a + (2 << 20), b, 100000));
    must(pread(g, b, sizeof b, 0) == sizeof b && !memcmp(a, b, sizeof b));
    puts(bad ? "NOT AS IT SHOULD BE" : "failing: all fine");
}

static void failed(void) {
    int f = open("/large", O_RDONLY);
    fill(a, 1, 0, sizeof a);
    must(read(f, b, sizeof b) == sizeof b && (!memcmp(b, "new", 3) || !memcmp(b, "los", 3)) && !memcmp(b + 4, a + 4, sizeof a - 4));
    must(!mkdir("/works", 0755) && !rmdir("/works"));
    puts(bad ? "NOT AS IT SHOULD BE" : "failed: all fine");
}

int main(int n, char **v) {
    setvbuf(stdout, 0, _IOLBF, 0);
    if (n > 2) torture(atoi(v[2]));
    else if (n > 1 && !strcmp(v[1], "fail")) failing();
    else if (n > 1 && !strcmp(v[1], "failed")) failed();
    else if (n > 1) look();
    else once();
    return bad > 0;
}
