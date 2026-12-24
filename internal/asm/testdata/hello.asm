*****************************************************************
*        HELLO WORLD - SIMPLE INTRODUCTION PROGRAM              *
*        S/360 ASSEMBLER FOR TSU TIMESHARING                    *
*        DEMONSTRATES INPUT, OUTPUT, AND STRING HANDLING        *
*        COPYRIGHT 2026 MOSHIX - ALL RIGHTS RESERVED            *
*****************************************************************
HELLO    CSECT
         USING HELLO,R15
*
* REGISTER EQUATES
R0       EQU   0
R1       EQU   1
R2       EQU   2
R3       EQU   3
R4       EQU   4
R5       EQU   5
R6       EQU   6
R7       EQU   7
R8       EQU   8
R9       EQU   9
R10      EQU   10
R11      EQU   11
R12      EQU   12
R13      EQU   13
R14      EQU   14
R15      EQU   15
*
*-----------------------------------------------------------------
* PRINT WELCOME MESSAGES
*-----------------------------------------------------------------
         XPRNT BANNER1,50
         XPRNT BANNER2,50
         XPRNT BANNER3,50
         XPRNT BLANK,1
         XPRNT MSG1,40
         XPRNT MSG2,40
         XPRNT MSG3,40
         XPRNT MSG4,40
         XPRNT BLANK,1
         XPRNT BANNER3,50
*
*-----------------------------------------------------------------
* ASK FOR USER'S NAME AND GREET THEM
*-----------------------------------------------------------------
         XPRNT BLANK,1
         XPRNT ASKNAME,30
*
* READ USER INPUT INTO INBUF
         XREAD INBUF,20
*
* NOW BUILD THE GREETING: "HELLO, " + NAME
* THE GREETING BUFFER ALREADY HAS "HELLO, " AT THE START
* WE NEED TO COPY THE NAME FROM INBUF TO GREET+7
*
* USE MVC TO COPY THE NAME (UP TO 20 CHARS)
* MVC GREET+8(20),INBUF COPIES INBUF TO POSITION 8 IN GREET
* (POSITION 8 BECAUSE GREET HAS CARRIAGE CONTROL CHAR + "HELLO, ")
         MVC   GREET+8(20),INBUF
*
* PRINT THE PERSONALIZED GREETING
         XPRNT GREET,30
         XPRNT BLANK,1
*
*-----------------------------------------------------------------
* DEMONSTRATE SIMPLE ARITHMETIC
*-----------------------------------------------------------------
         XPRNT MATH1,40
*
* LOAD FIRST NUMBER INTO R2
         L     R2,NUM1
* ADD SECOND NUMBER
         A     R2,NUM2
* STORE RESULT
         ST    R2,RESULT
*
* CONVERT RESULT TO DECIMAL AND PRINT
         XDECO R2,OUTLINE
         XPRNT OUTMSG,12
         XPRNT OUTLINE,12
*
*-----------------------------------------------------------------
* SAY GOODBYE
*-----------------------------------------------------------------
         XPRNT BLANK,1
         XPRNT GOODBYE,50
*
*-----------------------------------------------------------------
* END PROGRAM - BR R14 WITH R14=0 WILL HALT
*-----------------------------------------------------------------
         BR    R14
*
*-----------------------------------------------------------------
* DATA AREA
*-----------------------------------------------------------------
         DS    0F
NUM1     DC    F'25'
NUM2     DC    F'17'
RESULT   DS    F
*
* INPUT BUFFER FOR NAME (20 CHARS MAX)
INBUF    DS    CL20
*
* GREETING MESSAGE - SPACE (CC) + "HELLO, " FOLLOWED BY SPACE FOR NAME
GREET    DC    CL30' HELLO, '
*
* MESSAGES
BANNER1  DC    CL50'=================================================='
BANNER2  DC    CL50'        WELCOME TO S/360 ASSEMBLER!              '
BANNER3  DC    CL50'=================================================='
MSG1     DC    CL40' THIS IS YOUR FIRST ASSEMBLER PROGRAM  '
MSG2     DC    CL40' IT DEMONSTRATES:                      '
MSG3     DC    CL40'   - INPUT/OUTPUT WITH XREAD/XPRNT     '
MSG4     DC    CL40'   - STRING HANDLING WITH MVC          '
ASKNAME  DC    CL30' WHAT IS YOUR NAME? '
MATH1    DC    CL40' SIMPLE ARITHMETIC: 25 + 17 =          '
OUTMSG   DC    CL12' RESULT:    '
GOODBYE  DC    CL50' THANK YOU FOR TRYING THE ASSEMBLER! GOODBYE!'
BLANK    DC    CL1' '
*
* OUTPUT BUFFER FOR XDECO
OUTLINE  DS    CL12
*
         END   HELLO
