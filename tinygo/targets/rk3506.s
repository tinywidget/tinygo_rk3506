.syntax unified
.arch armv7-a
.arm
.section .text.rk3506_reset, "ax"
.global rk3506_reset
.type rk3506_reset, %function
rk3506_reset:
    ldr r0, =0x84000009             // PSCI SYSTEM_RESET
    .word 0xe1600070                // smc #0
    b .
