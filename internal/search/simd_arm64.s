//go:build arm64

#include "textflag.h"

// func indexNonASCIINEON(s string) int
// Precondition: len(s) >= 16.
TEXT ·indexNonASCIINEON(SB), NOSPLIT, $0-24
	MOVD s_base+0(FP), R0
	MOVD s_len+8(FP), R1
	MOVD R0, R8
	ADD  R1, R0, R2
	MOVD $0x8080808080808080, R6

	CMP $32, R1
	BLO tail16
	SUB $32, R2, R9

loop32:
	VLD1.P 32(R0), [V0.B16, V1.B16]
	VORR   V0.B16, V1.B16, V2.B16
	VMOV   V2.D[0], R3
	VMOV   V2.D[1], R4
	ORR    R3, R4, R5
	TST    R6, R5
	BNE    found32
	CMP    R9, R0
	BLS    loop32

tail16:
	SUB $16, R2, R9
	CMP R9, R0
	BHI last16
	VLD1.P 16(R0), [V0.B16]
	VMOV   V0.D[0], R3
	VMOV   V0.D[1], R4
	ORR    R3, R4, R5
	TST    R6, R5
	BNE    found16_post

last16:
	CMP R2, R0
	BHS notfound
	MOVD R9, R0
	VLD1 (R0), [V0.B16]
	VMOV V0.D[0], R3
	VMOV V0.D[1], R4
	ORR  R3, R4, R5
	TST  R6, R5
	BNE  found16

notfound:
	MOVD $-1, R0
	MOVD R0, ret+16(FP)
	RET

found32:
	SUB  $32, R0, R0
	VMOV V0.D[0], R5
	ANDS R6, R5, R5
	BNE  found_word
	ADD  $8, R0, R0
	VMOV V0.D[1], R5
	ANDS R6, R5, R5
	BNE  found_word
	ADD  $8, R0, R0
	VMOV V1.D[0], R5
	ANDS R6, R5, R5
	BNE  found_word
	ADD  $8, R0, R0
	VMOV V1.D[1], R5
	AND  R6, R5, R5
	B    found_word

found16_post:
	SUB $16, R0, R0

found16:
	ANDS R6, R3, R5
	BNE  found_word
	ADD  $8, R0, R0
	AND  R6, R4, R5

found_word:
	RBIT R5, R5
	CLZ  R5, R5
	LSR  $3, R5, R5
	SUB  R8, R0, R0
	ADD  R5, R0, R0
	MOVD R0, ret+16(FP)
	RET

// func indexAnchorNEON(s string, anchorLo, caseMask, hiMask byte) int
// Precondition: len(s) >= 16.
TEXT ·indexAnchorNEON(SB), NOSPLIT, $0-32
	MOVD  s_base+0(FP), R0
	MOVD  s_len+8(FP), R1
	MOVD  R0, R8
	ADD   R1, R0, R2
	SUB   $16, R2, R9

	MOVBU anchorLo+16(FP), R3
	VDUP  R3, V0.B16
	MOVBU caseMask+17(FP), R4
	VDUP  R4, V1.B16
	MOVBU hiMask+18(FP), R10
	CBNZ  R10, setup_hi

loop_ascii:
	VLD1.P 16(R0), [V2.B16]
	VORR   V1.B16, V2.B16, V3.B16
	VCMEQ  V0.B16, V3.B16, V3.B16
	VSHRN  $4, V3.H8, V3.B8
	VMOV   V3.D[0], R5
	CBNZ   R5, found_post
	CMP    R9, R0
	BLS    loop_ascii

	CMP  R2, R0
	BHS  notfound
	MOVD R9, R0
	VLD1 (R0), [V2.B16]
	VORR V1.B16, V2.B16, V3.B16
	VCMEQ V0.B16, V3.B16, V3.B16
	VSHRN $4, V3.H8, V3.B8
	VMOV  V3.D[0], R5
	CBNZ  R5, found
	B     notfound

setup_hi:
	MOVD $0x80, R7
	VDUP R7, V8.B16

loop_hi:
	VLD1.P 16(R0), [V2.B16]
	VORR   V1.B16, V2.B16, V3.B16
	VCMEQ  V0.B16, V3.B16, V3.B16
	VAND   V8.B16, V2.B16, V4.B16
	VCMEQ  V8.B16, V4.B16, V4.B16
	VORR   V4.B16, V3.B16, V3.B16
	VSHRN  $4, V3.H8, V3.B8
	VMOV   V3.D[0], R5
	CBNZ   R5, found_post
	CMP    R9, R0
	BLS    loop_hi

	CMP   R2, R0
	BHS   notfound
	MOVD  R9, R0
	VLD1  (R0), [V2.B16]
	VORR  V1.B16, V2.B16, V3.B16
	VCMEQ V0.B16, V3.B16, V3.B16
	VAND  V8.B16, V2.B16, V4.B16
	VCMEQ V8.B16, V4.B16, V4.B16
	VORR  V4.B16, V3.B16, V3.B16
	VSHRN $4, V3.H8, V3.B8
	VMOV  V3.D[0], R5
	CBNZ  R5, found

notfound:
	MOVD $-1, R0
	MOVD R0, ret+24(FP)
	RET

found_post:
	SUB $16, R0, R0

found:
	RBIT R5, R5
	CLZ  R5, R5
	LSR  $2, R5, R5
	SUB  R8, R0, R0
	ADD  R5, R0, R0
	MOVD R0, ret+24(FP)
	RET

// func indexAnchorPairNEON(s string, lo0, mask0, lo1, mask1, hiMask byte, gap int) int
// Precondition: len(s) - gap >= 16, gap >= 1.
TEXT ·indexAnchorPairNEON(SB), NOSPLIT, $0-40
	MOVD  s_base+0(FP), R0
	MOVD  s_len+8(FP), R1
	MOVD  gap+24(FP), R11
	SUB   R11, R1, R1
	MOVD  R0, R8
	ADD   R1, R0, R2
	SUB   $16, R2, R9
	ADD   R11, R0, R12

	MOVBU lo0+16(FP), R3
	VDUP  R3, V0.B16
	MOVBU mask0+17(FP), R4
	VDUP  R4, V1.B16
	MOVBU lo1+18(FP), R3
	VDUP  R3, V2.B16
	MOVBU mask1+19(FP), R4
	VDUP  R4, V3.B16

	MOVBU hiMask+20(FP), R10
	CBNZ  R10, setup_hi

loop_ascii:
	VLD1.P 16(R0), [V4.B16]
	VLD1.P 16(R12), [V5.B16]
	VORR   V1.B16, V4.B16, V6.B16
	VORR   V3.B16, V5.B16, V7.B16
	VCMEQ  V0.B16, V6.B16, V6.B16
	VCMEQ  V2.B16, V7.B16, V7.B16
	VAND   V7.B16, V6.B16, V6.B16
	VSHRN  $4, V6.H8, V6.B8
	VMOV   V6.D[0], R5
	CBNZ   R5, found_post
	CMP    R9, R0
	BLS    loop_ascii

	CMP   R2, R0
	BHS   notfound
	MOVD  R9, R0
	ADD   R11, R0, R12
	VLD1  (R0), [V4.B16]
	VLD1  (R12), [V5.B16]
	VORR  V1.B16, V4.B16, V6.B16
	VORR  V3.B16, V5.B16, V7.B16
	VCMEQ V0.B16, V6.B16, V6.B16
	VCMEQ V2.B16, V7.B16, V7.B16
	VAND  V7.B16, V6.B16, V6.B16
	VSHRN $4, V6.H8, V6.B8
	VMOV  V6.D[0], R5
	CBNZ  R5, found
	B     notfound

setup_hi:
	MOVD $0x80, R7
	VDUP R7, V8.B16

loop_hi:
	VLD1.P 16(R0), [V4.B16]
	VLD1.P 16(R12), [V5.B16]
	VORR   V1.B16, V4.B16, V6.B16
	VORR   V3.B16, V5.B16, V7.B16
	VCMEQ  V0.B16, V6.B16, V6.B16
	VCMEQ  V2.B16, V7.B16, V7.B16
	VAND   V7.B16, V6.B16, V6.B16
	VAND   V8.B16, V4.B16, V9.B16
	VCMEQ  V8.B16, V9.B16, V9.B16
	VORR   V9.B16, V6.B16, V6.B16
	VSHRN  $4, V6.H8, V6.B8
	VMOV   V6.D[0], R5
	CBNZ   R5, found_post
	CMP    R9, R0
	BLS    loop_hi

	CMP   R2, R0
	BHS   notfound
	MOVD  R9, R0
	ADD   R11, R0, R12
	VLD1  (R0), [V4.B16]
	VLD1  (R12), [V5.B16]
	VORR  V1.B16, V4.B16, V6.B16
	VORR  V3.B16, V5.B16, V7.B16
	VCMEQ V0.B16, V6.B16, V6.B16
	VCMEQ V2.B16, V7.B16, V7.B16
	VAND  V7.B16, V6.B16, V6.B16
	VAND  V8.B16, V4.B16, V9.B16
	VCMEQ V8.B16, V9.B16, V9.B16
	VORR  V9.B16, V6.B16, V6.B16
	VSHRN $4, V6.H8, V6.B8
	VMOV  V6.D[0], R5
	CBNZ  R5, found

notfound:
	MOVD $-1, R0
	MOVD R0, ret+32(FP)
	RET

found_post:
	SUB $16, R0, R0

found:
	RBIT R5, R5
	CLZ  R5, R5
	LSR  $2, R5, R5
	SUB  R8, R0, R0
	ADD  R5, R0, R0
	MOVD R0, ret+32(FP)
	RET
