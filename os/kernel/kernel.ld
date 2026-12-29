/* The kernel runs in the last 1 GB of the address space, wherever the machine put it in memory. */
ENTRY(_start)
IMAGE = 0xffffffffc0000000;
SECTIONS {
  . = IMAGE;
  __image = .;
  .text : AT(ADDR(.text) - IMAGE) { KEEP(*(.head)) *(.text .text.*) }
  . = ALIGN(4096); __rodata = .;
  .rodata : AT(ADDR(.rodata) - IMAGE) { *(.rodata .rodata.*) }
  . = ALIGN(4096); __data = .;
  .data : AT(ADDR(.data) - IMAGE) { *(.data .data.*) }
  . = ALIGN(4096);
  .boot (NOLOAD) : AT(ADDR(.boot) - IMAGE) { *(.boot) } /* tables that boot.s clears and fills before all else */
  __bss = .;
  .bss (NOLOAD) : AT(ADDR(.bss) - IMAGE) { *(.bss .bss.*) *(COMMON) }
  . = ALIGN(4096); __kept = .;
  .kept (NOLOAD) : AT(ADDR(.kept) - IMAGE) { *(.kept) } /* what a new start does not clear, see fall.rs */
  . = ALIGN(4096); __end = .;
  __size = ABSOLUTE(__end - __image);
  ASSERT(__size <= 0x200000, "the kernel outgrew 2 MB")
  /DISCARD/ : { *(.eh_frame*) *(.comment) *(.note*) }
}
