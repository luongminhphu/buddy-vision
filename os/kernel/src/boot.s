// The first instructions. They look like a Linux image, so QEMU and the Raspberry Pi's own starter can load them.
.macro drop                         // to the level where kernels run, with x0 kept in x20
    mov x20, x0
    msr daifset, #0xf
    mrs x1, CurrentEL
    cmp x1, #(2 << 2)
    b.ne 2f
    mov x1, #(1 << 31)              // the level below runs 64 bit code
    msr hcr_el2, x1
    mrs x1, cnthctl_el2
    orr x1, x1, #3                  // and may read the clock
    msr cnthctl_el2, x1
    msr cntvoff_el2, xzr
    mov x1, #0x3c5
    msr spsr_el2, x1
    adr x1, 2f
    msr elr_el2, x1
    eret
2:
.endm

.macro translate                    // with the table in x1
    mov x2, #0xff                   // 0: memory, 1: devices
    msr mair_el1, x2
    ldr x2, =0x2b5193519            // 39 bit addresses, 4 KB pages, 40 bit memory
    msr tcr_el1, x2
    msr ttbr0_el1, x1
    msr ttbr1_el1, x1
    mov x2, #(3 << 20)              // programs may use the vector registers; the kernel never does
    msr cpacr_el1, x2
    mov x2, #3                      // and read the clock
    msr cntkctl_el1, x2
    dsb sy
    tlbi vmalle1
    dsb sy
    isb
    mrs x2, sctlr_el1
    mov x3, #0x1005                 // translation and both caches
    orr x2, x2, x3
    ldr x3, =0x405c000              // programs may clean caches, clear memory by the line, and wait for events
    orr x2, x2, x3
    bic x2, x2, #(1 << 19)
    msr sctlr_el1, x2
    isb
.endm

.section .head, "ax"
.global _start
_start:
    b 1f
    .long 0
    .quad 0x200000                  // from the start of memory
    .quad __size
    .quad 0b1010                    // little endian, 4 KB pages
    .quad 0, 0, 0
    .ascii "ARM\x64"
    .long 0
1:  drop
    adrp x1, __bss
    add x1, x1, :lo12:__bss
    adrp x2, __end
3:  cmp x1, x2
    b.hs 4f
    stp xzr, xzr, [x1], #16
    b 3b
4:  adrp x1, BOOT_TABLE             // four pieces of 1 GB: devices, then memory
    add x1, x1, :lo12:BOOT_TABLE
    mov x2, #0x405                  // used, device, a block
    movk x2, #0x60, lsl #48         // never run
    str x2, [x1]
    mov x2, #0x701                  // used, shared, memory, a block
    mov x3, #0x40000000
    mov x6, x3
    mov x4, #1
5:  orr x5, x2, x3
    str x5, [x1, x4, lsl #3]
    add x3, x3, x6
    add x4, x4, #1
    cmp x4, #4
    b.ne 5b
    translate
    ldr x1, =STACK_TOP
    mov sp, x1
    ldr x1, =VECTORS
    msr vbar_el1, x1
    mov x0, x20
    msr tpidr_el1, xzr              // the number of this processor
    ldr x1, =main
    br x1

.global _second                     // the other processors, with their number in x0
_second:
    drop
    adrp x1, BOOT_TABLE
    add x1, x1, :lo12:BOOT_TABLE
    translate
    ldr x1, =STACK_TOP
    sub x1, x1, x20, lsl #16
    mov sp, x1
    ldr x1, =VECTORS
    msr vbar_el1, x1
    msr tpidr_el1, x20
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

.section .text
.balign 2048
.global VECTORS
VECTORS:
    entry 0; entry 1; entry 2; entry 3      // the kernel, on a program's stack: never
    entry 4; entry 5; entry 6; entry 7      // the kernel
    entry 8; entry 9; entry 10; entry 11    // a program
    entry 12; entry 13; entry 14; entry 15  // 32 bit programs: never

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

.section .bss
.balign 4096
.global BOOT_TABLE
BOOT_TABLE: .skip 4096
.balign 4096
.skip 262144                        // 64 KB for each processor
.global STACK_TOP
STACK_TOP:
