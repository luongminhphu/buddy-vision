// The first instructions. They look like a Linux image, so QEMU and the Raspberry Pi's own starter can load them.
// It may put them at any page of memory: until translation is on, addresses are only ever taken relative to here.
.macro drop                         // to the level where kernels run, with x0 kept in x20
    mov x20, x0
    msr daifset, #0xf
    mrs x1, CurrentEL
    cmp x1, #(2 << 2)
    b.ne 2f
    mov x1, #(1 << 31)              // the level below runs 64 bit code, and nothing it does comes back up here
    msr hcr_el2, x1
    isb
    mov x1, #0x33ff
    msr cptr_el2, x1
    msr hstr_el2, xzr
    mrs x1, id_aa64dfr0_el1         // nothing about debugging or counting comes up here either: whatever was there
    ubfx x1, x1, #8, #4             // before, nobody has set it. As Linux does: all counters are the level below's
    mov x2, #0
    cbz x1, 3f
    cmp x1, #15
    b.eq 3f
    mrs x2, pmcr_el0
    ubfx x2, x2, #11, #5
3:  msr mdcr_el2, x2
    msr vttbr_el2, xzr
    mov x1, #3                      // and may read the clock
    msr cnthctl_el2, x1
    msr cntvoff_el2, xzr
    mrs x1, midr_el1
    msr vpidr_el2, x1
    mrs x1, mpidr_el1
    msr vmpidr_el2, x1
.if TRYING
    adrp x1, ABOVE
    msr vbar_el2, x1
.endif
    ldr x1, =CONTROL                // whatever was there before: nobody has set it for the level below
    msr sctlr_el1, x1
    mov x1, #0x3c5
    msr spsr_el2, x1
    adr x1, 2f
    msr elr_el2, x1
    eret
2:  msr mdscr_el1, xzr
.endm

.equ CONTROL, 0x30d00818            // what must be set, and stacks in steps of 16; no translation and no caches
.equ CONTROL_ON, CONTROL | 0x1005 | 0x405c000 // both; and programs may clean caches, clear memory by the line, and wait for events

.macro translate                    // with the first tables of BOOT_TABLES
    adrp x1, BOOT_TABLES
    msr ttbr0_el1, x1
    add x1, x1, #(3 * 4096)
    msr ttbr1_el1, x1
    ldr x2, =0x4404ff               // 0: memory, 1: devices, 2: memory that is not kept in caches
    msr mair_el1, x2
    ldr x2, =0x2b5193519            // 39 bit addresses, 4 KB pages, 40 bit memory
    msr tcr_el1, x2
    mov x2, #(3 << 20)              // programs may use the vector registers; the kernel never does
    msr cpacr_el1, x2
    mov x2, #0xf7                   // and read the clock; whoever waits for an event wakes every 65536 ticks at the latest
    msr cntkctl_el1, x2
    dsb sy
    tlbi vmalle1
    ic iallu
    dsb sy
    isb
    ldr x2, =CONTROL_ON
    mrs x3, id_aa64mmfr1_el1        // where the processor can (a Pi 5, not a Pi 4), it refuses to let the kernel follow
    ubfx x3, x3, #20, #4            // a program's address by mistake: the kernel has its own way to that memory
    cbz x3, 9f
    bic x2, x2, #(1 << 23)          // so on every way in
    .inst 0xd500419f                // and from now on: msr pan, #1
9:  msr sctlr_el1, x2
    isb
.endm

.macro link table, index, to        // an entry that leads to another table; the index is in a register
    orr x9, \to, #3
    str x9, [\table, \index, lsl #3]
.endm

.section .head, "ax"
.global _start
_start:
    b 1f
    .long 0
    .quad 0x200000                  // from the start of memory
    .quad __size
    .quad 0b1010                    // little endian, 4 KB pages, anywhere in memory
    .quad 0, 0, 0
    .ascii "ARM\x64"
    .long 0
1:  drop
    // Seven tables. One tree of three shows this page where it is, for the step from there to where the kernel is
    // linked. The other shows the whole kernel there, and the device tree where all memory will appear: see memory.rs.
    adrp x1, BOOT_TABLES
    mov x2, x1
    add x3, x1, #(7 * 4096)
3:  stp xzr, xzr, [x2], #16
    cmp x2, x3
    b.ne 3b
    adrp x19, _start
    mov x10, #0x703                 // used, shared, memory, a page
    add x2, x1, #4096
    add x3, x1, #(2 * 4096)
    ubfx x4, x19, #30, #9
    link x1, x4, x2
    ubfx x4, x19, #21, #9
    link x2, x4, x3
    ubfx x4, x19, #12, #9
    orr x5, x19, x10
    str x5, [x3, x4, lsl #3]
    add x1, x1, #(3 * 4096)
    add x2, x1, #4096
    add x3, x1, #(2 * 4096)
    mov x4, #511
    link x1, x4, x2
    link x2, xzr, x3
    ldr x6, =__size
4:  str x5, [x3], #8
    add x5, x5, #4096
    subs x6, x6, #4096
    b.hi 4b
    add x3, x1, #(3 * 4096)
    ubfx x4, x20, #30, #9
    link x1, x4, x3
    ubfx x4, x20, #21, #9
    and x5, x20, #~0x1fffff
    orr x5, x5, x10
    sub x5, x5, #2                  // a block of 2 MB, and the next one, as the tree may lie across the border
                                    // shortcut: not across one of 1 GB; no known starter puts it there
    str x5, [x3, x4, lsl #3]
    add x4, x4, #1
    and x4, x4, #511
    add x5, x5, #0x200000
    str x5, [x3, x4, lsl #3]
    adrp x1, BOOT_TABLES            // what a cache still holds of that place is older than what was just written
    add x2, x1, #(7 * 4096)
    dmb sy
5:  dc ivac, x1
    add x1, x1, #64
    cmp x1, x2
    b.ne 5b
    translate
    ldr x1, =6f
    br x1
6:  ldr x1, =__bss
    ldr x2, =__kept
7:  cmp x1, x2
    b.hs 8f
    stp xzr, xzr, [x1], #16
    b 7b
8:  ldr x1, =STACK_TOP
    mov sp, x1
    ldr x1, =VECTORS
    msr vbar_el1, x1
    msr tpidr_el1, xzr              // the number of this processor
    mov x0, x20
    mov x1, x19
    bl main

.global _others                     // where the other processors begin: each has its own place, two instructions long
_others:
    .irp n, 1, 2, 3
    mov x0, #\n
    b 1f
    .endr
1:  drop
    translate
    ldr x1, =STACK_TOP
    sub x1, x1, x20, lsl #16
    mov sp, x1
    ldr x1, =VECTORS
    msr vbar_el1, x1
    msr tpidr_el1, x20
    mov x0, x20
    ldr x1, =second
    br x1
.ltorg

.macro entry where
.balign 128
    sub sp, sp, #288
    stp x0, x1, [sp]
    mov x0, #\where
    b save
.endm

.macro fall where                   // a mistake of the kernel. Its stack may be what is wrong, so another is taken
.balign 128
    mov x0, #\where
    mov x1, sp
    mrs x2, tpidr_el1
    ldr x3, =LAST_STACKS
    sub x3, x3, x2, lsl #13
    mov sp, x3
    bl fell
.endm

.section .text
.if TRYING                          // the level above, where an emulator has it: a call from the kernel to there makes
.balign 4096                        // a memory error, as a card that does not answer does
ABOVE:
    .skip 0x400
    mrs x9, hcr_el2
    orr x9, x9, #0x100
    orr x9, x9, #0x20
    msr hcr_el2, x9
    eret
.endif
.balign 2048
.global VECTORS
VECTORS:
    fall 0; fall 1; fall 2; fall 3          // the kernel, on a program's stack: never
    fall 4; fall 5; fall 6                  // the kernel
.balign 128                                 // it lets no memory error in, but at take_error, where that is all it wants
    eret
    entry 8; entry 9; entry 10; entry 11    // a program
    fall 12; fall 13; fall 14; fall 15      // 32 bit programs: never

save:
    stp x2, x3, [sp, #16]
    stp x4, x5, [sp, #32]
    stp x6, x7, [sp, #48]
    stp x8, x9, [sp, #64]
    stp x10, x11, [sp, #80]
    stp x12, x13, [sp, #96]
    stp x14, x15, [sp, #112]
    stp x16, x17, [sp, #128]
    stp x18, x19, [sp, #144]
    stp x20, x21, [sp, #160]
    stp x22, x23, [sp, #176]
    stp x24, x25, [sp, #192]
    stp x26, x27, [sp, #208]
    stp x28, x29, [sp, #224]
    mrs x2, sp_el0
    stp x30, x2, [sp, #240]
    mrs x2, elr_el1
    mrs x3, spsr_el1
    stp x2, x3, [sp, #256]
    mov x1, sp
    bl trap
restore:
    ldp x2, x3, [sp, #256]
    msr elr_el1, x2
    msr spsr_el1, x3
    ldp x30, x2, [sp, #240]
    msr sp_el0, x2
    ldp x28, x29, [sp, #224]
    ldp x26, x27, [sp, #208]
    ldp x24, x25, [sp, #192]
    ldp x22, x23, [sp, #176]
    ldp x20, x21, [sp, #160]
    ldp x18, x19, [sp, #144]
    ldp x16, x17, [sp, #128]
    ldp x14, x15, [sp, #112]
    ldp x12, x13, [sp, #96]
    ldp x10, x11, [sp, #80]
    ldp x8, x9, [sp, #64]
    ldp x6, x7, [sp, #48]
    ldp x4, x5, [sp, #32]
    ldp x2, x3, [sp, #16]
    ldp x0, x1, [sp]
    add sp, sp, #288
    eret

.global take_error
take_error:
    msr daifclr, #4
    isb
    msr daifset, #4
    mrs x0, esr_el1
    ret

.global begin                       // this processor starts to take turns
begin:
    sub sp, sp, #288
    mov x0, sp
    bl take_turns
    b restore

.arch_extension fp
.arch_extension simd
.global keep_floats                 // 32 registers of 16 bytes, then two of 8
keep_floats:
    .irp r, 0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31
    str q\r, [x0, #(\r * 16)]
    .endr
    mrs x1, fpsr
    mrs x2, fpcr
    add x0, x0, #512
    stp x1, x2, [x0]
    ret
.global load_floats
load_floats:
    .irp r, 0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31
    ldr q\r, [x0, #(\r * 16)]
    .endr
    add x0, x0, #512
    ldp x1, x2, [x0]
    msr fpsr, x1
    msr fpcr, x2
    ret

// Copying, 64 bytes at a step: what goes through a pipe is copied twice, and pictures go to bv-face through pipes. The
// one that comes with Rust takes 8 at a step, without the vector registers like this one, and three times the
// instructions. The places may not overlap; any may lie askew.
.section .text
.global memcpy
memcpy:                             // x0: to, x1: from, x2: how much; x0 stays
    mov x3, x0
    b 2f
1:  ldp x4, x5, [x1]
    ldp x6, x7, [x1, #16]
    ldp x8, x9, [x1, #32]
    ldp x10, x11, [x1, #48]
    stp x4, x5, [x3]
    stp x6, x7, [x3, #16]
    stp x8, x9, [x3, #32]
    stp x10, x11, [x3, #48]
    add x1, x1, #64
    add x3, x3, #64
    sub x2, x2, #64
2:  cmp x2, #64
    b.hs 1b
    b 4f
3:  ldr x4, [x1], #8
    str x4, [x3], #8
    sub x2, x2, #8
4:  cmp x2, #8
    b.hs 3b
    cbz x2, 6f
5:  ldrb w4, [x1], #1
    strb w4, [x3], #1
    subs x2, x2, #1
    b.ne 5b
6:  ret

// A page that every program finds in its memory, in the form of the small library that Linux puts there. With it a
// program reads the clock without asking the kernel: Go does so several times for every goroutine it wakes.
.section .data
.balign 4096
.global SHARED
SHARED:
    .ascii "\x7f""ELF"                               // a library for 64 bit ARM, with two program headers
    .byte 2, 1, 1, 0
    .quad 0
    .short 3, 183
    .long 1
    .quad 0, 64, 0
    .long 0
    .short 64, 56, 2, 0, 0, 0
    .long 1, 5                                      // the whole page, to read and to run
    .quad 0, 0, 0, 4096, 4096, 4096
    .long 2, 4                                      // where the tables are
    .quad 3f - SHARED, 3f - SHARED, 3f - SHARED, 4f - 3f, 4f - 3f, 8
3:  .quad 4, 5f - SHARED, 5, 8f - SHARED, 6, 6f - SHARED, 10, 9f - 8f, 11, 24
    .quad 0x6ffffff0, 51f - SHARED, 0x6ffffffc, 7f - SHARED, 0x6ffffffd, 1, 0, 0
4:
5:  .long 1, 2, 1, 0, 0                             // one chain with the one name
51: .short 0, 2
    .balign 8
6:  .quad 0, 0, 0                                   // the names: none, then the clock
    .long 81f - 8f
    .byte 0x12, 0
    .short 1
    .quad shared_clock - SHARED, 99f - shared_clock
7:  .short 1, 0, 2, 1                               // the version that programs ask for
    .long 0x75fcb89, 20, 0
    .long 82f - 8f, 0
8:  .byte 0
81: .asciz "__kernel_clock_gettime"
82: .asciz "LINUX_2.6.39"
9:
    .balign 8
.global SHARED_STARTED, SHARED_PER_TICK             // set once at the start, as main.rs has them
SHARED_STARTED: .quad 0
SHARED_PER_TICK: .quad 0
shared_clock:                                       // x0: which clock, x1: where the seconds and nanoseconds go
    cmp w0, #1                                      // since the start
    b.eq 1f
    cbnz w0, 2f                                     // neither that nor the date: the kernel knows
    ldr x9, SHARED_STARTED
    b 3f
1:  mov x9, #0
3:  isb                                             // or the processor may read it before what the program did last
    mrs x10, cntvct_el0
    ldr x11, SHARED_PER_TICK
    mul x12, x10, x11
    umulh x13, x10, x11
    extr x12, x13, x12, #32
    add x12, x12, x9
    mov x13, #0xca00
    movk x13, #0x3b9a, lsl #16                      // 1 000 000 000
    udiv x14, x12, x13
    msub x12, x14, x13, x12
    stp x14, x12, [x1]
    mov w0, #0
    ret
2:  mov x8, #113
    svc #0
    ret
99:
    .balign 4096

.section .boot, "aw", %nobits
.balign 4096
BOOT_TABLES: .skip 28672

.section .bss
.balign 4096
.global STACKS, STACK_TOP
STACKS: .skip 262144                // 64 KB for each processor; memory.rs takes the lowest page of each away
STACK_TOP:
.skip 32768                         // 8 KB for each, when the first one is of no use any more
LAST_STACKS:
