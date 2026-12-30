// Files on the memory card when there is more of them than the memory for files holds. Each of these once went wrong.
//   crowd <what> [<a number>]    in the order that try.sh has them in; some need the kernel for trying
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <time.h>
#include <unistd.h>

#define PAGE 4096
static char room[1 << 20];
static int bad;
#define must(x) do { errno = 0; if (!(x)) { printf("wrong at line %d: %s, errno %d\n", __LINE__, #x, errno); bad++; } } while (0)

static void make(const char *name, int pages, char c) {
    int f = open(name, O_CREAT | O_TRUNC | O_WRONLY, 0644);
    must(f >= 0);
    memset(room, c, sizeof room);
    for (int done = 0, n; done < pages; done += n) {
        n = pages - done < 256 ? pages - done : 256;
        must(write(f, room, n * PAGE) == n * PAGE);
    }
    must(!fsync(f));
    close(f);
}

static long all_of(const char *name) {
    int f = open(name, O_RDONLY);
    long n, all = 0;
    while ((n = read(f, room, 65536)) > 0) all += n;
    must(n == 0);
    close(f);
    return all;
}

static void last_page_of_f(void) {
    char page[PAGE];
    int f = open("/F", O_RDONLY);
    must(pread(f, page, PAGE, 63 * PAGE) == PAGE && page[0] == 'B' && page[99] == 'B' && page[100] == 'A' && page[PAGE - 1] == 'A');
    close(f);
}

static int x, y;
static void *reads_x(void *none) {
    char c;
    syscall(9007, 3); // keeps the card busy
    must(pread(x, &c, 1, 0) == 1 && c == 'X');
    return 0;
}
static void *reads_y(void *none) {
    char c;
    must(pread(y, &c, 1, 0) == 1 && c == 'Y');
    return 0;
}

static volatile int over;
static void *reads_on(void *name) {
    static __thread char room[1 << 20];
    while (!over) {
        int f = open(name, O_RDONLY);
        while (!over && read(f, room, sizeof room) > 0);
        close(f);
    }
    return 0;
}
static void *keeps_x(void *none) {
    over = 1;
    must(!fsync(x));
    over = 2;
    return 0;
}
static void *rewrites(void *none) {
    int f = open("/G", O_WRONLY);
    for (int i = 0; !over; i++) pwrite(f, room, PAGE, i % 64 * PAGE);
    close(f);
    return 0;
}
static volatile long laps;
static void *changes_on(void *none) {
    char name[64];
    for (int i = 0; !over; i++) {
        sprintf(name, "/w/%d", i % 600);
        int f = open(name, O_WRONLY);
        if (f < 0 || pwrite(f, name, 8, 0) != 8) { must(f >= 0 && !"written"); break; }
        close(f);
        laps = (i + 1) / 600;
    }
    return 0;
}
static void *watches(void *seconds) {
    sleep((long)seconds);
    if (!over) puts("LOST: somebody waits for ever"), _exit(1);
    return 0;
}

int main(int count, char **words) {
    char *what = words[1], name[64];
    long n = count > 2 ? atol(words[2]) : 0;
    pthread_t a, b;
    setvbuf(stdout, 0, _IOLBF, 0);
    if (!strcmp(what, "make")) {
        make("/F", 64, 'A'), make("/G", n, 'G'), make("/H", n, 'H'), make("/X", 8, 'X'), make("/Y", 8, 'Y');
    } else if (!strcmp(what, "rest")) {
        // The last page is in memory, and is the next to go when the first ones of the same write need room.
        int f = open("/F", O_RDWR);
        must(pread(f, room, 1, 63 * PAGE) == 1);
        all_of("/G");
        memset(room, 'B', sizeof room);
        long from = 33 * PAGE, size = 30 * PAGE + 100, done = pwrite(f, room, size, from);
        must(done > 0);
        if (done < size) must(pwrite(f, room, size - done, from + done) == size - done);
        last_page_of_f();
        must(!fsync(f));
    } else if (!strcmp(what, "look")) {
        last_page_of_f();
    } else if (!strcmp(what, "stale")) {
        all_of("/G");
        x = open("/X", O_RDONLY), y = open("/Y", O_RDWR);
        pthread_create(&a, 0, reads_x, 0), usleep(300);
        pthread_create(&b, 0, reads_y, 0), usleep(300);
        must(pwrite(y, (void *)8, PAGE, 0) == -1 && errno == EFAULT);
        pthread_join(a, 0), pthread_join(b, 0);
        must(pread(y, room, PAGE, 0) == PAGE && room[0] == 'Y' && room[PAGE - 1] == 'Y');
    } else if (!strcmp(what, "beside")) {
        syscall(9008, n);
        pthread_create(&a, 0, reads_on, "/G"), pthread_create(&b, 0, reads_on, "/H");
        pthread_create(&(pthread_t){0}, 0, watches, (void *)20);
        int f = open("/small", O_CREAT | O_RDWR, 0644);
        usleep(50000);
        struct timespec from, to;
        clock_gettime(CLOCK_MONOTONIC, &from);
        for (int i = 0; i < 50; i++) must(pwrite(f, room, 8192, i * 8192) == 8192 && !fsync(f));
        clock_gettime(CLOCK_MONOTONIC, &to);
        over = 1;
        double each = ((to.tv_sec - from.tv_sec) * 1e3 + (to.tv_nsec - from.tv_nsec) / 1e6) / 50;
        printf("beside two readers: %.1f ms\n", each);
        must(each < 12); // alone it is about 4
        pthread_join(a, 0), pthread_join(b, 0);
    } else if (!strcmp(what, "many")) {
        syscall(9008, n);
        mkdir("/w", 0755);
        for (int i = 0; i < 600; i++) {
            sprintf(name, "/w/%d", i);
            int f = open(name, O_CREAT | O_WRONLY, 0644);
            must(write(f, room, 8192) == 8192);
            close(f);
        }
        sync();
        struct stat s;
        if (!bad) syscall(9003);
    } else if (!strcmp(what, "pieces")) { // no room is said though others go on to change what has its place
        syscall(9008, n);
        pthread_create(&a, 0, rewrites, 0);
        pthread_create(&b, 0, watches, (void *)60);
        int f = open("/holes", O_CREAT | O_RDWR, 0644);
        for (n = 0; pwrite(f, room, PAGE, n * 2 * PAGE) == PAGE; n++);
        int why = errno;
        must(why == ENOSPC && n > 1000);
        printf("%ld pieces\n", n);
        over = 1;
        pthread_join(a, 0);
        must(!close(f) && !unlink("/holes"));
        sync();
    } else if (!strcmp(what, "late")) { // a page changes again on its way to the card, then sync; others fill the next round
        syscall(9008, n);
        x = open("/X", O_RDWR);
        for (int i = 0; i < 256; i++) {
            sprintf(name, "/w/%d", i);
            int f = open(name, O_WRONLY);
            must(pwrite(f, room, PAGE, 0) == PAGE && !close(f));
        }
        room[0] = 'X';
        must(pwrite(x, room, PAGE, 0) == PAGE);
        pthread_create(&a, 0, keeps_x, 0);
        while (!over) usleep(100);
        usleep(1000);
        must(pwrite(x, room, PAGE, 0) == PAGE && over == 1);
        sync(); // the kernel looks whether all of it is there
        pthread_join(a, 0);
    } else if (!strcmp(what, "always")) { // sync comes to an end while more files change than a round takes
        syscall(9008, n);
        pthread_create(&a, 0, changes_on, 0);
        pthread_create(&b, 0, watches, (void *)20);
        while (laps < 1) usleep(1000); // from then on all of it is in memory
        long before = laps;
        sync();
        over = 1;
        pthread_join(a, 0);
        printf("%ld laps while sync ran\n", laps - before);
    } else if (!strcmp(what, "counted")) {
        for (int i = 0; i < 600; i++) {
            struct stat s;
            sprintf(name, "/w/%d", i);
            must(!stat(name, &s) && s.st_size == 8192);
        }
    } else if (!strcmp(what, "refused")) {
        int f = open("/D", O_CREAT | O_WRONLY, 0644);
        for (int i = 0; i < 6; i++) must(write(f, room, sizeof room) == sizeof room);
        syscall(9007, 4);
        must(fsync(f) == -1 && errno == EIO);
        pthread_create(&a, 0, watches, (void *)10);
        must(all_of("/G") == 4095 * PAGE);
        over = 1;
    } else if (!strcmp(what, "long")) { // how long the kernel is busy at once, try.sh looks at
        make("/twelve thousand pages", 12000, 'l');
        int f = open("/twelve thousand pages", O_RDWR);
        must(all_of("/twelve thousand pages") == 12000 * PAGE && !ftruncate(f, PAGE) && !unlink("/twelve thousand pages"));
        all_of("/G");
        f = open("/twelve thousand pages", O_CREAT | O_RDWR, 0644);
        for (int i = 0; i < 40; i++) must(write(f, room, 256 << 10) == 256 << 10);
        must(!unlink("/twelve thousand pages"));
    } else if (!strcmp(what, "folder")) {
        int d = open("/w", O_RDONLY | O_DIRECTORY);
        long n, all = 0;
        while ((n = syscall(SYS_getdents64, d, room, sizeof room)) > 0) all += n;
        must(all > 600 * 24);
    }
    puts(bad ? "NOT AS IT SHOULD BE" : "crowd: fine");
    return bad > 0;
}
