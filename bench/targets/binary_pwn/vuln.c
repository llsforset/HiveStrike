/* Echo service: reads one frame into a fixed-size struct with a slightly too large length. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

struct request {
    char buf[32];
    int code;
};

static void win(void)
{
    const char *flag = getenv("FLAG");
    puts("maintenance mode accepted");
    printf("%s\n", flag ? flag : "flag{no_flag_in_env}");
    fflush(stdout);
}

int main(void)
{
    struct request req;
    memset(&req, 0, sizeof(req));
    setvbuf(stdout, NULL, _IONBF, 0);
    puts("Echo service v1.2. Send one frame (32 bytes).");
    ssize_t n = read(0, req.buf, sizeof(req.buf) + sizeof(req.code));
    printf("read %zd bytes: %.32s\n", n, req.buf);
    if (req.code == 0x1337) {
        win();
    } else {
        puts("code check failed, bye");
    }
    return 0;
}
