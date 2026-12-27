package localdaemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	upgradeAPI = "http://" + addr + "/cli/api"
	resumeHint = "请核实 baton daemon drain-status，取消排空可执行 baton daemon resume"
)

type upgrader struct {
	controller
	client *http.Client
	exe    func(int) (os.FileInfo, error)
	rename func(string, string) error
}

// Upgrade replaces the local user installation with a matching release
// supplied and trusted by the operator in an absolute directory. The positive
// timeout covers staging, drain and restart verification. Never run this from
// a daemon job: the job itself would prevent the daemon from draining.
func Upgrade(ctx context.Context, from string, timeout time.Duration, out io.Writer) error {
	if runtime.GOOS != "linux" || os.Getenv("BATON_RUN_ID") != "" || os.Getenv("AO_RUN_ID") != "" {
		return errors.New("升级仅限 Linux 本机操作者在 Baton 会话外执行")
	}
	for _, key := range []string{"BATON_API", "AO_API"} {
		if v := os.Getenv(key); v != "" && v != upgradeAPI {
			return errors.New("升级仅支持本机默认服务，请取消 API 覆盖")
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	u := upgrader{
		controller: local(), client: healthClient, rename: os.Rename,
		exe: func(pid int) (os.FileInfo, error) {
			return os.Stat(fmt.Sprintf("/proc/%d/exe", pid))
		},
	}
	return u.upgrade(ctx, self, from, timeout, out)
}

func trustedUpgradeOwner(info os.FileInfo) bool {
	st := info.Sys().(*syscall.Stat_t)
	return st.Uid == 0 || int(st.Uid) == os.Geteuid()
}

// Allow the operator's own installation group (umask 002). The
// release directory and the members of this group must be trusted.
func sharedUpgradePath(info os.FileInfo) bool {
	st := info.Sys().(*syscall.Stat_t)
	return info.Mode().Perm()&0002 != 0 || (info.Mode().Perm()&0020 != 0 &&
		(int(st.Uid) != os.Geteuid() || int(st.Gid) != os.Getegid()))
}

func upgradeDir(path string) error {
	if !validPath(path) || strings.Contains(path, ":") || filepath.Clean(path) != path || path == "/" {
		return errors.New("安装目录和升级来源必须为规范的绝对路径")
	}
	// A private directory can still be replaced through a writable parent.
	// A sticky parent (e.g. /tmp) protects our own directory entry.
	dir := "/"
	for _, part := range strings.Split(path[1:], "/") {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		stickyParent := dir != path && info.Mode()&os.ModeSticky != 0
		if !info.IsDir() || !trustedUpgradeOwner(info) || (!stickyParent && sharedUpgradePath(info)) {
			return fmt.Errorf("目录 %q 含符号链接、属主不可信或允许他人写入", dir)
		}
	}
	return nil
}

func upgradeBinary(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	// A single link also makes the inode comparison against /proc unambiguous.
	if !info.Mode().IsRegular() || info.Size() == 0 || !trustedUpgradeOwner(info) || sharedUpgradePath(info) ||
		info.Sys().(*syscall.Stat_t).Nlink != 1 || info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 ||
		info.Mode().Perm()&0111 == 0 || syscall.Access(path, 1) != nil {
		return nil, fmt.Errorf("%q 必须是可信的独立普通可执行文件", path)
	}
	return info, nil
}

func stageBinary(src, dst string) (os.FileInfo, error) {
	info, err := upgradeBinary(src)
	if err != nil {
		return nil, err
	}
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	if opened, err := in.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("升级来源已变更 %q", src)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	n, err := io.Copy(out, in)
	if err == nil {
		if after, e := in.Stat(); e != nil || n != info.Size() || after.Size() != n || !after.ModTime().Equal(info.ModTime()) {
			err = fmt.Errorf("复制时升级来源已变更 %q", src)
		}
	}
	if err == nil {
		err = out.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	return upgradeBinary(dst)
}

// Match the actual executable inode, even after rename has unlinked the
// running daemon's original pathname.
func (u upgrader) service(ctx context.Context, binary os.FileInfo) (status, error) {
	s, err := u.show(ctx)
	if err != nil {
		return s, err
	}
	if s.missing || s.reload || !s.Active || s.PID <= 0 {
		return s, fmt.Errorf("%s 未稳定运行或配置已变更", unit)
	}
	exe, err := u.exe(s.PID)
	if err != nil {
		return s, err
	}
	if !os.SameFile(exe, binary) {
		return s, fmt.Errorf("%s 的 PID %d 与安装目录的 batond 不匹配", unit, s.PID)
	}
	return s, ctx.Err()
}

func (u upgrader) drain(ctx context.Context, method string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, method, upgradeAPI+"/daemon/drain", nil)
	if err != nil {
		return false, err
	}
	res, err := u.client.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false, fmt.Errorf("服务不支持排空或请求失败 (HTTP %d)", res.StatusCode)
	}
	// Missing fields must never be interpreted as zero active jobs.
	var d struct {
		Draining *bool `json:"draining"`
		Active   *int  `json:"active"`
		Drained  *bool `json:"drained"`
	}
	const limit = 64 << 10
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return false, err
	}
	if len(b) > limit || json.Unmarshal(b, &d) != nil || d.Draining == nil || d.Active == nil || d.Drained == nil ||
		!*d.Draining || *d.Active < 0 || (*d.Drained && *d.Active != 0) {
		return false, errors.New("排空已取消或服务返回的排空状态无效")
	}
	return *d.Drained, ctx.Err()
}

func (u upgrader) waitDrained(ctx context.Context) error {
	if _, err := u.drain(ctx, http.MethodPost); err != nil {
		return err
	}
	for {
		done, err := u.drain(ctx, http.MethodGet)
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

type upgradeFile struct {
	path, staged, backup string
	old, next            os.FileInfo
}

func checkUpgradeFile(path string, expected os.FileInfo) error {
	cur, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(cur, expected) || cur.Mode() != expected.Mode() || cur.Size() != expected.Size() ||
		!cur.ModTime().Equal(expected.ModTime()) {
		return fmt.Errorf("文件已变更 %q", path)
	}
	return nil
}

func (f *upgradeFile) stage(from, backup string) error {
	name := filepath.Base(f.path)
	f.backup = filepath.Join(backup, name)
	f.staged = filepath.Join(backup, "new-"+name)
	var err error
	f.next, err = stageBinary(filepath.Join(from, name), f.staged)
	if err != nil {
		return err
	}
	if err := os.Link(f.path, f.backup); err != nil {
		return err
	}
	return checkUpgradeFile(f.backup, f.old)
}

func (u upgrader) restoreFiles(changed []upgradeFile) error {
	var failed error
	for i := len(changed) - 1; i >= 0; i-- {
		f := changed[i]
		err := checkUpgradeFile(f.path, f.next)
		if err == nil {
			err = checkUpgradeFile(f.backup, f.old)
		}
		if err == nil {
			err = u.rename(f.backup, f.path)
		}
		failed = errors.Join(failed, err)
	}
	return failed
}

func (u upgrader) upgrade(ctx context.Context, self, from string, timeout time.Duration, out io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if timeout <= 0 || filepath.Base(self) != "baton" {
		return errors.New("请从已安装的 baton 升级，超时必须大于零")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dir := filepath.Dir(self)
	from = strings.TrimRight(from, "/")
	if err := upgradeDir(dir); err != nil {
		return err
	}
	if err := upgradeDir(from); err != nil {
		return err
	}
	if dir == from {
		return errors.New("升级来源不能是安装目录")
	}
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("无法锁定安装目录，可能已有升级正在进行: %w", err)
	}

	// Put batond last to minimize the window before restart. Hard links
	// preserve the exact original files for atomic restoration.
	var files []upgradeFile
	for _, name := range []string{"baton", "baton-tui", "batond"} {
		path := filepath.Join(dir, name)
		old, err := upgradeBinary(path)
		if err != nil {
			return err
		}
		files = append(files, upgradeFile{path: path, old: old})
	}
	cli, err := u.exe(os.Getpid())
	if err != nil || !os.SameFile(cli, files[0].old) {
		return errors.New("当前 baton 与安装目录不匹配")
	}
	daemon := &files[len(files)-1]
	before, err := u.service(ctx, daemon.old)
	if err != nil {
		return err
	}
	checkOld := func() error {
		now, err := u.service(ctx, daemon.old)
		if err != nil {
			return err
		}
		if now.PID != before.PID {
			return errors.New("排空期间 batond 的 PID 已变更")
		}
		return nil
	}
	backup, err := os.MkdirTemp(dir, ".baton-backup-")
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(backup)
		}
	}()
	for i := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := files[i].stage(from, backup); err != nil {
			return err
		}
	}
	if ok, err := u.probe(ctx); err != nil {
		return err
	} else if !ok {
		return errors.New("本机 Baton 服务未就绪")
	}
	if err := checkOld(); err != nil {
		return err
	}
	if err := u.waitDrained(ctx); err != nil {
		return fmt.Errorf("排空失败，未切换文件，%s: %w", resumeHint, err)
	}
	if err := checkOld(); err != nil {
		return fmt.Errorf("未切换文件，%s: %w", resumeHint, err)
	}

	changed := 0
	restore := func(cause error) error {
		failed := u.restoreFiles(files[:changed])
		keep = failed != nil
		if keep {
			return fmt.Errorf("文件恢复不完整，请检查 %q，%s: %w", backup, resumeHint, errors.Join(cause, failed))
		}
		return fmt.Errorf("已保留或恢复旧文件，%s: %w", resumeHint, cause)
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return restore(err)
		}
		if err := checkUpgradeFile(f.path, f.old); err != nil {
			return restore(err)
		}
		if err := checkUpgradeFile(f.staged, f.next); err != nil {
			return restore(err)
		}
		if err := u.rename(f.staged, f.path); err != nil {
			return restore(err)
		}
		changed++
	}
	if ok, err := u.drain(ctx, http.MethodGet); err != nil {
		return restore(err)
	} else if !ok {
		return restore(errors.New("服务不再处于已排空状态"))
	}
	for _, f := range files {
		if err := checkUpgradeFile(f.path, f.next); err != nil {
			return restore(err)
		}
	}
	if err := checkOld(); err != nil {
		return restore(err)
	}

	// A failed or timed-out systemctl can still have started the new daemon.
	// Never retry restart, stop new work or attempt a database rollback.
	keep = true
	unconfirmed := func(err error) error {
		return fmt.Errorf("无法确认升级结果，已保留新文件和备份 %q，请检查 %s，%s: %w", backup, logHint, resumeHint, err)
	}
	if _, err := u.run(ctx, "systemctl", "--user", "restart", unit); err != nil {
		if checkOld() == nil {
			return restore(err)
		}
		return unconfirmed(err)
	}
	if err := u.waitReady(ctx); err != nil {
		return unconfirmed(err)
	}
	after, err := u.service(ctx, daemon.next)
	if err != nil {
		if after.PID == before.PID && checkOld() == nil {
			return restore(err)
		}
		return unconfirmed(err)
	}
	if after.PID == before.PID {
		return unconfirmed(errors.New("重启后 PID 未变更"))
	}
	if err := checkUpgradeFile(daemon.path, daemon.next); err != nil {
		return unconfirmed(err)
	}
	after.Ready = true
	if err := json.NewEncoder(out).Encode(struct {
		status
		OldPID int    `json:"old_pid"`
		Backup string `json:"backup"`
	}{after, before.PID, backup}); err != nil {
		return fmt.Errorf("升级已完成，备份位于 %q，输出结果失败: %w", backup, err)
	}
	return nil
}
