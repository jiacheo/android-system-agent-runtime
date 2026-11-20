// sar-exec: namespace helper for the System Agent Runtime daemon (sard). Runs as root, from /system/bin.
//
//   sar-exec anchor --kind agent|gui --root DIR --base DIR --home DIR --run DIR [--netns-pid PID]
//                   [--gui-state DIR] [--hostname NAME]
//       Builds one private filesystem view of an Agent environment and holds its namespaces open.
//       Prints "READY <pid>" on stdout once the view is complete, then sleeps until killed.
//       kind=agent: base read-only + nosuid, the Agent volume at /home/agent, contract socket dir at /run/sar.
//       kind=gui:   same base, nosuid too, except the one file that must be set-user-ID: chromium's sandbox helper,
//                   bound on its own without nosuid. The Agent volume (for upload and download) and the browser
//                   state at /run/sar-gui. The Agent's own view never sees it.
//       Both views get a fresh /dev, /dev/pts instance, /dev/shm, /tmp, and /proc mounted hidepid=invisible,
//       so processes of other UIDs (other environments, Android, the GUI user) are not listed.
//       Without --netns-pid a new network namespace is created (own loopback, FR-ISO-06); with it the view
//       joins that environment's network namespace.
//
//   sar-exec enter --pid ANCHOR [--pid-start T] --uid U --gid G [--groups a,b] [--cwd DIR] [--cgroup DIR]
//                  [--memcg DIR] [--nproc N] [--oom ADJ] [--env-fd N] [--restrict] [--setsid] [--ctty] -- ARGV...
//       Joins the anchor's namespaces, switches to U/G, and execs ARGV inside the environment.
//       --pid-start: the anchor's start time (field 22 of /proc/PID/stat); a process that merely has the anchor's
//       old PID is refused. --env-fd: the environment for ARGV, NUL-separated NAME=VALUE entries read from that
//       descriptor after the switch to U/G. The caller of the contract chooses it, so nothing that runs as root
//       here ever runs with it.
//       --restrict: empty capability bounding set and no_new_privs (Agent processes). GUI processes keep the
//       bounding set so the browser's setuid sandbox can start.
//
// Isolation does not depend on PID or user namespaces (the stock Android GKI kernel ships without them).
// It rests on the same mechanism as the Android app sandbox: every environment has its own Linux UIDs.
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <grp.h>
#include <sched.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mount.h>
#include <sys/prctl.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/types.h>
#include <unistd.h>
#include <linux/capability.h>

extern char **environ;

static void die(const char *what) {
  fprintf(stderr, "sar-exec: %s: %s\n", what, strerror(errno));
  exit(126);
}
static void diex(const char *what, const char *arg) {
  fprintf(stderr, "sar-exec: %s %s: %s\n", what, arg ? arg : "", strerror(errno));
  exit(126);
}
static const char *opt(int argc, char **argv, const char *name) {
  for (int i = 2; i < argc - 1; i++) {
    if (!strcmp(argv[i], "--")) return NULL;
    if (!strcmp(argv[i], name)) return argv[i + 1];
  }
  return NULL;
}
static int flag(int argc, char **argv, const char *name) {
  for (int i = 2; i < argc; i++) {
    if (!strcmp(argv[i], "--")) return 0;
    if (!strcmp(argv[i], name)) return 1;
  }
  return 0;
}
static void path(char *out, size_t n, const char *root, const char *rel) { snprintf(out, n, "%s%s", root, rel); }

#ifndef MS_NOSYMFOLLOW
#define MS_NOSYMFOLLOW 256 /* Linux 5.10 */
#endif

static void bindm(const char *src, const char *dst, unsigned long extra, int ro) {
  if (mount(src, dst, NULL, MS_BIND | MS_REC, NULL)) diex("bind", dst);
  unsigned long f = MS_BIND | MS_REMOUNT | extra | (ro ? MS_RDONLY : 0);
  if (mount(NULL, dst, NULL, f, NULL)) diex("remount", dst);
}
static void tmpfs(const char *dst, const char *opts, unsigned long extra) {
  if (mount("tmpfs", dst, "tmpfs", MS_NOSUID | MS_NODEV | extra, opts)) diex("tmpfs", dst);
}
static void touch(const char *p, mode_t m) {
  int fd = open(p, O_CREAT | O_WRONLY | O_CLOEXEC, m);
  if (fd < 0) diex("create", p);
  close(fd);
}
static void mkdirp(const char *p, mode_t m) {
  if (mkdir(p, m) && errno != EEXIST) diex("mkdir", p);
}

static int do_anchor(int argc, char **argv) {
  const char *kind = opt(argc, argv, "--kind"), *root = opt(argc, argv, "--root"), *base = opt(argc, argv, "--base");
  const char *home = opt(argc, argv, "--home"), *run = opt(argc, argv, "--run"), *netpid = opt(argc, argv, "--netns-pid");
  const char *guist = opt(argc, argv, "--gui-state"), *host = opt(argc, argv, "--hostname");
  if (!kind || !root || !base || !home || !run) { fprintf(stderr, "anchor: missing arguments\n"); return 2; }
  int gui = !strcmp(kind, "gui");
  if (gui && !guist) { fprintf(stderr, "anchor: gui needs --gui-state\n"); return 2; }
  if (netpid) {
    char p[64]; snprintf(p, sizeof p, "/proc/%s/ns/net", netpid);
    int fd = open(p, O_RDONLY | O_CLOEXEC);
    if (fd < 0 || setns(fd, CLONE_NEWNET)) die("join network namespace");
    close(fd);
  } else if (unshare(CLONE_NEWNET)) die("new network namespace");
  if (unshare(CLONE_NEWNS | CLONE_NEWUTS)) die("new mount/uts namespace");
  if (mount(NULL, "/", NULL, MS_REC | MS_PRIVATE, NULL)) die("make / private");
  sethostname(host ? host : "sar", strlen(host ? host : "sar"));

  char p[4096], q[4096];
  // base: read-only and nosuid in both views. The graphical view needs exactly one set-user-ID program, the
  // browser's sandbox helper: it is bound as a file of its own without nosuid, so no other set-user-ID file of
  // the base (su, mount, passwd, ...) can raise privileges there.
  bindm(base, root, MS_NODEV | MS_NOSUID, 1);
  if (gui) {
    snprintf(q, sizeof q, "%s/usr/lib/chromium/chrome-sandbox", base);
    path(p, sizeof p, root, "/usr/lib/chromium/chrome-sandbox");
    if (!access(q, F_OK)) bindm(q, p, MS_NODEV, 1);
    // the browser's managed policy, prepared by sard: the base image's own files plus the rule that keeps
    // file:// addresses inside the Agent's home
    snprintf(q, sizeof q, "%s/browser-policy", run);
    path(p, sizeof p, root, "/etc/chromium/policies/managed");
    if (!access(q, F_OK) && !access(p, F_OK)) bindm(q, p, MS_NOSUID | MS_NODEV | MS_NOEXEC, 1);
  }
  path(p, sizeof p, root, "/home/agent");
  if (gui) {
    // The browser opens the Agent's files but follows none of the Agent's links: a link in the home pointing at
    // the browser's own state (/run/sar-gui: cookies, X authority) would otherwise be read with the browser's
    // identity. An older kernel ignores or refuses the flag; sard logs when the mount does not carry it.
    if (mount(home, p, NULL, MS_BIND | MS_REC, NULL)) diex("bind", p);
    if (mount(NULL, p, NULL, MS_BIND | MS_REMOUNT | MS_NOSUID | MS_NODEV | MS_NOSYMFOLLOW, NULL) &&
        mount(NULL, p, NULL, MS_BIND | MS_REMOUNT | MS_NOSUID | MS_NODEV, NULL)) diex("remount", p);
  } else {
    bindm(home, p, MS_NOSUID | MS_NODEV, 0);
  }
  path(p, sizeof p, root, "/tmp"); tmpfs(p, "mode=1777,size=512m", 0);
  path(p, sizeof p, root, "/var/tmp"); tmpfs(p, "mode=1777,size=64m", 0);
  path(p, sizeof p, root, "/run"); tmpfs(p, "mode=0755,size=16m", 0);
  // identity files and resolver for this environment (written by sard)
  snprintf(q, sizeof q, "%s/passwd", run); path(p, sizeof p, root, "/etc/passwd"); bindm(q, p, MS_NOSUID | MS_NODEV, 1);
  snprintf(q, sizeof q, "%s/group", run); path(p, sizeof p, root, "/etc/group"); bindm(q, p, MS_NOSUID | MS_NODEV, 1);
  snprintf(q, sizeof q, "%s/resolv.conf", run); path(p, sizeof p, root, "/etc/resolv.conf"); bindm(q, p, MS_NOSUID | MS_NODEV, 1);
  snprintf(q, sizeof q, "%s/hosts", run); path(p, sizeof p, root, "/etc/hosts"); bindm(q, p, MS_NOSUID | MS_NODEV, 1);
  snprintf(q, sizeof q, "%s/profile", run); path(p, sizeof p, root, "/etc/profile"); bindm(q, p, MS_NOSUID | MS_NODEV, 1);
  // runtime glue: the `sar` contract client
  snprintf(q, sizeof q, "%s/bin", run); path(p, sizeof p, root, "/sar/bin"); bindm(q, p, MS_NOSUID | MS_NODEV, 1);
  if (!gui) {
    path(p, sizeof p, root, "/run/sar"); mkdirp(p, 0755);
    snprintf(q, sizeof q, "%s/sock", run); bindm(q, p, MS_NOSUID | MS_NODEV | MS_NOEXEC, 0);
  } else {
    path(p, sizeof p, root, "/run/sar-gui"); mkdirp(p, 0700);
    bindm(guist, p, MS_NOSUID | MS_NODEV, 0);
  }
  // /dev
  path(p, sizeof p, root, "/dev"); tmpfs(p, "mode=0755,size=64k", MS_NOEXEC);
  const char *nodes[] = {"null", "zero", "full", "random", "urandom", "tty", NULL};
  for (int i = 0; nodes[i]; i++) {
    snprintf(q, sizeof q, "/dev/%s", nodes[i]);
    snprintf(p, sizeof p, "%s/dev/%s", root, nodes[i]);
    touch(p, 0666);
    if (mount(q, p, NULL, MS_BIND, NULL)) diex("bind", q);
  }
  path(p, sizeof p, root, "/dev/pts"); mkdirp(p, 0755);
  if (mount("devpts", p, "devpts", MS_NOSUID | MS_NOEXEC, "newinstance,ptmxmode=0666,mode=0620")) die("devpts");
  path(p, sizeof p, root, "/dev/ptmx"); if (symlink("pts/ptmx", p)) die("ptmx");
  path(p, sizeof p, root, "/dev/shm"); mkdirp(p, 01777); tmpfs(p, "mode=1777,size=256m", 0);
  path(p, sizeof p, root, "/dev/fd"); symlink("/proc/self/fd", p);
  path(p, sizeof p, root, "/dev/stdin"); symlink("/proc/self/fd/0", p);
  path(p, sizeof p, root, "/dev/stdout"); symlink("/proc/self/fd/1", p);
  path(p, sizeof p, root, "/dev/stderr"); symlink("/proc/self/fd/2", p);
  path(p, sizeof p, root, "/dev"); if (mount(NULL, p, NULL, MS_BIND | MS_REMOUNT | MS_RDONLY | MS_NOSUID | MS_NOEXEC, NULL)) {
    // a remount of a tmpfs is not a bind; keep it writable-by-root only (mode 0755) if this fails
  }
  path(p, sizeof p, root, "/proc");
  if (mount("proc", p, "proc", MS_NOSUID | MS_NODEV | MS_NOEXEC, "hidepid=invisible") &&
      mount("proc", p, "proc", MS_NOSUID | MS_NODEV | MS_NOEXEC, "hidepid=2")) die("proc");
  path(p, sizeof p, root, "/sys");
  if (mount("sysfs", p, "sysfs", MS_NOSUID | MS_NODEV | MS_NOEXEC | MS_RDONLY, NULL)) {
    // sysfs is optional
  }
  // switch root: the "pivot_root . ." idiom keeps no old root reachable
  if (chdir(root)) die("chdir root");
  if (syscall(SYS_pivot_root, ".", ".")) die("pivot_root");
  if (umount2(".", MNT_DETACH)) die("detach old root");
  if (chdir("/")) die("chdir /");
  // bring up loopback (the daemon configures eth0 from outside)
  printf("READY %d\n", getpid());
  fflush(stdout);
  // nothing more is said: sard's ends of the pipes close with ours
  int devnull = open("/dev/null", O_RDWR);
  if (devnull >= 0) {
    dup2(devnull, 0); dup2(devnull, 1); dup2(devnull, 2);
    if (devnull > 2) close(devnull);
  }
  signal(SIGTERM, SIG_DFL);
  for (;;) pause();
}

static void writefile(const char *p, const char *v) {
  int fd = open(p, O_WRONLY | O_CLOEXEC);
  if (fd < 0) diex("open", p);
  if (write(fd, v, strlen(v)) < 0) diex("write", p);
  close(fd);
}

// The start time of process pid as text (field 22 of /proc/PID/stat), "" if it cannot be read.
static void proc_start(const char *pid, char *out, size_t n) {
  char p[64], buf[1024];
  out[0] = 0;
  snprintf(p, sizeof p, "/proc/%s/stat", pid);
  int fd = open(p, O_RDONLY | O_CLOEXEC);
  if (fd < 0) return;
  ssize_t len = read(fd, buf, sizeof buf - 1);
  close(fd);
  if (len <= 0) return;
  buf[len] = 0;
  char *s = strrchr(buf, ')');   // the command name may contain spaces and parentheses
  if (!s) return;
  int field = 2;
  for (char *t = strtok(s + 1, " "); t; t = strtok(NULL, " ")) {
    if (++field == 22) { snprintf(out, n, "%s", t); return; }
  }
}

// Reads the environment for ARGV from fd: NUL-separated NAME=VALUE entries, at most 1 MiB.
static char **read_env(int fd) {
  size_t cap = 1 << 20, len = 0;
  char *buf = malloc(cap + 1);
  if (!buf) die("environment");
  for (;;) {
    ssize_t r = read(fd, buf + len, cap - len);
    if (r < 0 && errno == EINTR) continue;
    if (r < 0) die("read environment");
    if (r == 0) break;
    len += (size_t)r;
    if (len == cap) { errno = E2BIG; die("environment"); }
  }
  close(fd);
  buf[len] = 0;
  size_t count = 0;
  for (size_t i = 0; i < len; i++) if (!buf[i]) count++;
  char **env = calloc(count + 2, sizeof(char *));
  if (!env) die("environment");
  size_t k = 0;
  for (char *s = buf; s < buf + len; s += strlen(s) + 1) if (*s && strchr(s, '=')) env[k++] = s;
  env[k] = NULL;
  return env;
}

static int do_enter(int argc, char **argv) {
  int at = -1;
  for (int i = 2; i < argc; i++) if (!strcmp(argv[i], "--")) { at = i + 1; break; }
  if (at < 0 || at >= argc) { fprintf(stderr, "enter: missing -- ARGV\n"); return 2; }
  const char *pid = opt(argc, argv, "--pid"), *uid = opt(argc, argv, "--uid"), *gid = opt(argc, argv, "--gid");
  const char *groups = opt(argc, argv, "--groups"), *cwd = opt(argc, argv, "--cwd"), *cg = opt(argc, argv, "--cgroup");
  const char *memcg = opt(argc, argv, "--memcg"), *nproc = opt(argc, argv, "--nproc"), *oom = opt(argc, argv, "--oom");
  const char *pidstart = opt(argc, argv, "--pid-start"), *envfd = opt(argc, argv, "--env-fd");
  if (!pid || !uid || !gid) { fprintf(stderr, "enter: missing --pid/--uid/--gid\n"); return 2; }
  uid_t u = (uid_t)atol(uid); gid_t g = (gid_t)atol(gid);
  if (u == 0 || g == 0) { fprintf(stderr, "enter: refusing uid/gid 0\n"); return 2; }
  char p[256], me[32];
  snprintf(me, sizeof me, "%d", getpid());
  if (cg) { snprintf(p, sizeof p, "%s/cgroup.procs", cg); writefile(p, me); }
  if (memcg) { snprintf(p, sizeof p, "%s/cgroup.procs", memcg); writefile(p, me); }
  if (oom) { writefile("/proc/self/oom_score_adj", oom); }
  // open all namespace handles first: after joining the mount namespace /proc is the environment's
  const char *ns[] = {"net", "uts", "mnt"};
  int nst[] = {CLONE_NEWNET, CLONE_NEWUTS, CLONE_NEWNS};
  int fds[3];
  for (int i = 0; i < 3; i++) {
    snprintf(p, sizeof p, "/proc/%s/ns/%s", pid, ns[i]);
    fds[i] = open(p, O_RDONLY | O_CLOEXEC);
    if (fds[i] < 0) diex("open", p);
  }
  // The handles are open: if PID is still the process that started at the given time, they are that process's
  // namespaces. If the anchor died and its PID went to another process, they are not, and nothing is joined.
  if (pidstart && *pidstart) {
    char now[64];
    proc_start(pid, now, sizeof now);
    if (strcmp(now, pidstart)) { fprintf(stderr, "sar-exec: the environment's anchor is gone\n"); return 126; }
  }
  for (int i = 0; i < 3; i++) { if (setns(fds[i], nst[i])) diex("setns", ns[i]); close(fds[i]); }
  if (chdir("/")) die("chdir /");
  // supplementary groups
  gid_t gl[32]; int ng = 0;
  if (groups && *groups) {
    char buf[512]; snprintf(buf, sizeof buf, "%s", groups);
    for (char *t = strtok(buf, ","); t && ng < 32; t = strtok(NULL, ",")) gl[ng++] = (gid_t)atol(t);
  }
  if (nproc) { struct rlimit rl = {(rlim_t)atol(nproc), (rlim_t)atol(nproc)}; setrlimit(RLIMIT_NPROC, &rl); }
  if (flag(argc, argv, "--restrict")) {
    // every capability the running kernel knows, not only those this file was compiled against
    for (int c = 0; prctl(PR_CAPBSET_READ, c, 0, 0, 0) >= 0; c++) prctl(PR_CAPBSET_DROP, c, 0, 0, 0);
  }
  if (setgroups(ng, gl)) die("setgroups");
  if (setresgid(g, g, g)) die("setgid");
  if (setresuid(u, u, u)) die("setuid");
  if (flag(argc, argv, "--restrict") && prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)) die("no_new_privs");
  prctl(PR_CAP_AMBIENT, PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0);
  // from here on this process is the environment's user: take the environment the caller chose
  if (envfd) environ = read_env(atoi(envfd));
  umask(022);
  if (cwd && chdir(cwd)) { if (chdir("/home/agent")) chdir("/"); }
  if (!cwd && chdir("/home/agent")) chdir("/");
  if (flag(argc, argv, "--setsid") || flag(argc, argv, "--ctty")) setsid();
  if (flag(argc, argv, "--ctty")) ioctl(0, TIOCSCTTY, 0);
  signal(SIGPIPE, SIG_DFL);
  execvp(argv[at], &argv[at]);
  fprintf(stderr, "sar-exec: %s: %s\n", argv[at], strerror(errno));
  return 127;
}

int main(int argc, char **argv) {
  if (argc < 2) { fprintf(stderr, "usage: sar-exec anchor|enter ...\n"); return 2; }
  if (!strcmp(argv[1], "anchor")) return do_anchor(argc, argv);
  if (!strcmp(argv[1], "enter")) return do_enter(argc, argv);
  fprintf(stderr, "sar-exec: unknown command %s\n", argv[1]);
  return 2;
}
