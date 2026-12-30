// SPDX-License-Identifier: GPL-2.0-or-later
// The child only lives while the source owns its input pipe. Never expose
// a room number via command-line arguments or start a shell.
#pragma once
#ifdef _WIN32
#include <windows.h>
#else
#include <errno.h>
#include <signal.h>
#include <spawn.h>
#include <sys/socket.h>
#include <sys/wait.h>
#include <unistd.h>
extern char **environ;
#endif

struct bridge {
#ifdef _WIN32
    HANDLE process, commands, events;
#else
    pid_t pid;
    int fd;
#endif
    char line[128];
    size_t used;
};

#ifdef _WIN32
static void bridge_stop(struct bridge *b)
{
    if (!b->process)
        return;
    CloseHandle(b->commands);
    if (WaitForSingleObject(b->process, 1200) == WAIT_TIMEOUT)
        TerminateProcess(b->process, 1);
    CloseHandle(b->events);
    CloseHandle(b->process);
    b->process = NULL;
}

static bool bridge_start(struct bridge *b, const char *command)
{
    WCHAR path[32768];
    HMODULE module;
    if (!GetModuleHandleExW(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS |
                                GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                            (LPCWSTR)&bridge_start, &module))
        return false;
    DWORD n = GetModuleFileNameW(module, path, 32768);
    if (!n || n >= 32768)
        return false;
    WCHAR *file = wcsrchr(path, L'\\');
    if (!file || file - path > 32740)
        return false;
    wcscpy(file + 1, L"obs-link-peer6.exe");
    SECURITY_ATTRIBUTES sa = {sizeof(sa), NULL, TRUE};
    STARTUPINFOEXW si = {0};
    si.StartupInfo.cb = sizeof(si);
    PROCESS_INFORMATION pi = {0};
    HANDLE child_in = NULL, child_out = NULL;
    bool ok = false;
    SIZE_T bytes = 0;
    if (!CreatePipe(&child_in, &b->commands, &sa, 0) ||
        !CreatePipe(&b->events, &child_out, &sa, 0) ||
        !SetHandleInformation(b->commands, HANDLE_FLAG_INHERIT, 0) ||
        !SetHandleInformation(b->events, HANDLE_FLAG_INHERIT, 0))
        goto done;
    // Only inherit the two control handles, even if other plugins are active.
    InitializeProcThreadAttributeList(NULL, 1, 0, &bytes);
    si.lpAttributeList = bmalloc(bytes);
    if (!InitializeProcThreadAttributeList(si.lpAttributeList, 1, 0, &bytes)) {
        bfree(si.lpAttributeList);
        si.lpAttributeList = NULL;
        goto done;
    }
    HANDLE handles[] = {child_in, child_out};
    if (!UpdateProcThreadAttribute(si.lpAttributeList, 0, PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
                                   handles, sizeof(handles), NULL, NULL))
        goto done;
    si.StartupInfo.dwFlags = STARTF_USESTDHANDLES;
    si.StartupInfo.hStdInput = child_in;
    si.StartupInfo.hStdOutput = si.StartupInfo.hStdError = child_out;
    if (!CreateProcessW(path, NULL, NULL, NULL, TRUE,
                        CREATE_NO_WINDOW | EXTENDED_STARTUPINFO_PRESENT, NULL, NULL,
                        &si.StartupInfo, &pi))
        goto done;
    CloseHandle(pi.hThread);
    b->process = pi.hProcess;
    DWORD written;
    ok = WriteFile(b->commands, command, (DWORD)strlen(command), &written, NULL) &&
         written == strlen(command);
done:
    if (si.lpAttributeList) {
        DeleteProcThreadAttributeList(si.lpAttributeList);
        bfree(si.lpAttributeList);
    }
    if (child_in)
        CloseHandle(child_in);
    if (child_out)
        CloseHandle(child_out);
    if (!ok) {
        if (b->process)
            bridge_stop(b);
        else {
            if (b->commands)
                CloseHandle(b->commands);
            if (b->events)
                CloseHandle(b->events);
        }
    }
    return ok;
}

static int bridge_read(struct bridge *b, char *c)
{
    DWORD available, got;
    if (!PeekNamedPipe(b->events, NULL, 0, NULL, &available, NULL))
        return -1;
    if (!available)
        return 0;
    return ReadFile(b->events, c, 1, &got, NULL) && got == 1 ? 1 : -1;
}

#else
static void bridge_stop(struct bridge *b)
{
    if (b->pid <= 0)
        return;
    close(b->fd);
    for (int i = 0; i < 60; ++i) {
        int ret = waitpid(b->pid, NULL, WNOHANG);
        if (ret == b->pid || (ret < 0 && errno == ECHILD)) {
            b->pid = 0;
            return;
        }
        os_sleep_ms(20);
    }
    kill(b->pid, SIGKILL);
    while (waitpid(b->pid, NULL, 0) < 0 && errno == EINTR) {
    }
    b->pid = 0;
}
static bool bridge_start(struct bridge *b, const char *command)
{
    char path[4096];
    const char *binary = obs_get_module_binary_path(obs_current_module());
    if (!binary || binary[0] != '/' || strlen(binary) >= sizeof(path) - 32)
        return false;
    strcpy(path, binary);
    strcpy(strrchr(path, '/') + 1, "obs-link-peer6");
    int pair[2];
    if (socketpair(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0, pair) != 0)
        return false;
    posix_spawn_file_actions_t actions;
    bool init = posix_spawn_file_actions_init(&actions) == 0;
    char *args[] = {path, NULL};
    pid_t pid;
    bool ok = init && !posix_spawn_file_actions_adddup2(&actions, pair[1], STDIN_FILENO) &&
              !posix_spawn_file_actions_adddup2(&actions, pair[1], STDOUT_FILENO) &&
              !posix_spawn(&pid, path, &actions, NULL, args, environ);
    if (init)
        posix_spawn_file_actions_destroy(&actions);
    close(pair[1]);
    if (!ok) {
        close(pair[0]);
        return false;
    }
    b->pid = pid;
    b->fd = pair[0];
    if (send(b->fd, command, strlen(command), MSG_NOSIGNAL) != (ssize_t)strlen(command)) {
        bridge_stop(b);
        return false;
    }
    return true;
}
static int bridge_read(struct bridge *b, char *c)
{
    int n = recv(b->fd, c, 1, MSG_DONTWAIT);
    if (n < 0 && (errno == EAGAIN || errno == EWOULDBLOCK || errno == EINTR))
        return 0;
    return n == 1 ? 1 : -1;
}
#endif

// Non-blocking. Return a complete line, no events, or EOF/protocol failure.
static int bridge_poll(struct bridge *b)
{
    char c;
    int n;
    while ((n = bridge_read(b, &c)) == 1) {
        if (c == '\n') {
            b->line[b->used] = 0;
            b->used = 0;
            return 1;
        }
        if (b->used >= sizeof b->line - 1)
            return -1;
        if (c != '\r')
            b->line[b->used++] = c;
    }
    return n;
}
