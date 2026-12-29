/* The kernel runs at the top of the address space. BASE is where the machine puts it in memory. */
ENTRY(_start)
KOFF = 0xffffff8000000000;
BASE = 0x40200000;
SECTIONS {
  . = KOFF + BASE;
  __image = .;
  .text : AT(ADDR(.text) - KOFF) { KEEP(*(.head)) *(.text .text.*) }
  . = ALIGN(4096); __rodata = .;
  .rodata : AT(ADDR(.rodata) - KOFF) { *(.rodata .rodata.*) }
  . = ALIGN(4096); __data = .;
  .data : AT(ADDR(.data) - KOFF) { *(.data .data.*) }
  . = ALIGN(16); __bss = .;
  .bss (NOLOAD) : AT(ADDR(.bss) - KOFF) { *(.bss .bss.*) *(COMMON) }
  . = ALIGN(4096); __kept = .;
  .kept (NOLOAD) : AT(ADDR(.kept) - KOFF) { *(.kept) } /* what a new start does not clear, see fall.rs */
  . = ALIGN(4096); __end = .;
  __size = ABSOLUTE(__end - __image);
  /DISCARD/ : { *(.eh_frame*) *(.comment) *(.note*) }
}
