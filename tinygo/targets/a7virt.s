.syntax unified
.arch armv7-a
.arm
.section .text.a7virt_off, "ax"
.global a7virt_off
.type a7virt_off, %function
a7virt_off:
    ldr r0, =0x84000008             // PSCI SYSTEM_OFF
    .word 0xe1400070                // hvc #0
    bx lr
