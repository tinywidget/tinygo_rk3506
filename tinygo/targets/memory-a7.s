// memcpy, memmove and memset with the Cortex-A7's NEON unit. TinyGo's own for
// this target go byte by byte. These read at any address, so they need the MMU
// on, and they aren't for the memory of devices.
.syntax unified
.arch armv7-a
.fpu neon-vfpv4
.arm

// r0 stays what it was: it is the result. r12 is where to write.
.section .text.memmove, "ax"
.balign 32
.global memmove
.type memmove, %function
.global memcpy
.type memcpy, %function
memmove:
    sub r3, r0, r1
    cmp r3, r2
    blo backward                    // it would overwrite what it still has to read
memcpy:
    mov r12, r0
    cmp r2, #32
    blo 6f
1:  tst r12, #15                    // write at multiples of 16
    beq 2f
    ldrb r3, [r1], #1
    strb r3, [r12], #1
    sub r2, r2, #1
    b 1b
2:  subs r2, r2, #64
    blo 4f
3:  pld [r1, #256]
    vld1.8 {d0-d3}, [r1]!
    vld1.8 {d4-d7}, [r1]!
    subs r2, r2, #64
    vst1.8 {d0-d3}, [r12:128]!
    vst1.8 {d4-d7}, [r12:128]!
    bhs 3b
4:  tst r2, #32                     // the lower 6 bits are still right
    beq 5f
    vld1.8 {d0-d3}, [r1]!
    vst1.8 {d0-d3}, [r12:128]!
5:  tst r2, #16
    and r2, r2, #15
    beq 6f
    vld1.8 {d0-d1}, [r1]!
    vst1.8 {d0-d1}, [r12:128]!
6:  cmp r2, #0
    bxeq lr
7:  ldrb r3, [r1], #1
    strb r3, [r12], #1
    subs r2, r2, #1
    bne 7b
    bx lr

backward:
    add r1, r1, r2
    add r12, r0, r2
    cmp r2, #32
    blo 4f
1:  tst r12, #15
    beq 2f
    ldrb r3, [r1, #-1]!
    strb r3, [r12, #-1]!
    sub r2, r2, #1
    b 1b
2:  subs r2, r2, #32
    blo 3f
    sub r1, r1, #32
    sub r12, r12, #32
    pld [r1, #-256]
    vld1.8 {d0-d3}, [r1]
    vst1.8 {d0-d3}, [r12:128]
    b 2b
3:  add r2, r2, #32
4:  subs r2, r2, #1
    bxlo lr
    ldrb r3, [r1, #-1]!
    strb r3, [r12, #-1]!
    b 4b

.section .text.memset, "ax"
.balign 32
.global memset
.type memset, %function
memset:
    mov r12, r0
    cmp r2, #32
    blo 4f
1:  tst r12, #15
    beq 2f
    strb r1, [r12], #1
    sub r2, r2, #1
    b 1b
2:  vdup.8 q0, r1
    vmov q1, q0
    subs r2, r2, #32
    blo 5f
3:  subs r2, r2, #32
    vst1.8 {d0-d3}, [r12:128]!
    bhs 3b
5:  add r2, r2, #32
4:  subs r2, r2, #1
    bxlo lr
    strb r1, [r12], #1
    b 4b

// a7_turn(dst, src, dst step, src step, n) turns n squares of 8x8 16-bit pixels
// a quarter. The squares are next to each other in src. The steps, in bytes,
// lead from one row to the next, and may be negative: that sets the direction.
.section .text.a7_turn, "ax"
.balign 32
.global a7_turn
.type a7_turn, %function
a7_turn:
    push {r4, lr}
    ldr r4, [sp, #8]
1:  mov r12, r1
    vld1.16 {q8}, [r12], r3
    vld1.16 {q9}, [r12], r3
    vld1.16 {q10}, [r12], r3
    vld1.16 {q11}, [r12], r3
    vld1.16 {q12}, [r12], r3
    vld1.16 {q13}, [r12], r3
    vld1.16 {q14}, [r12], r3
    vld1.16 {q15}, [r12], r3
    vtrn.16 q8, q9
    vtrn.16 q10, q11
    vtrn.16 q12, q13
    vtrn.16 q14, q15
    vtrn.32 q8, q10
    vtrn.32 q9, q11
    vtrn.32 q12, q14
    vtrn.32 q13, q15
    vswp d17, d24
    vswp d19, d26
    vswp d21, d28
    vswp d23, d30
    vst1.16 {q8}, [r0], r2
    vst1.16 {q9}, [r0], r2
    vst1.16 {q10}, [r0], r2
    vst1.16 {q11}, [r0], r2
    vst1.16 {q12}, [r0], r2
    vst1.16 {q13}, [r0], r2
    vst1.16 {q14}, [r0], r2
    vst1.16 {q15}, [r0], r2
    add r1, r1, #16
    subs r4, r4, #1
    bne 1b
    pop {r4, pc}
