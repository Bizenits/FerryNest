package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/platform"
)

// RelocateSpace changes where a space lives on this computer.
//
//   - move=true: the folder (with everything in it) is moved to newPath,
//     which must not exist yet or be empty. The engine keeps its index, so
//     nothing is re-downloaded and no other computer notices.
//   - move=false: the space switches to another, existing folder. That
//     folder is indexed from scratch and merged with the other computers
//     (files only there are uploaded, missing ones downloaded, different
//     versions kept as conflicts). The old folder is left untouched.
func (a *Agent) RelocateSpace(ctx context.Context, id, newPath string, move bool) error {
	sp, _ := a.findSpace(id)
	if sp == nil {
		return uerr("空间不存在")
	}
	a.mu.Lock()
	ls := a.cfg.Spaces[sp.FolderID]
	if ls == nil {
		a.mu.Unlock()
		return uerr("空间未在本机同步")
	}
	if a.moving[sp.FolderID] == "moving" {
		a.mu.Unlock()
		return uerr("正在移动，请稍候")
	}
	old := ls.Path
	a.mu.Unlock()

	target, err := a.validateTarget(newPath, sp.FolderID, move)
	if err != nil {
		return err
	}
	if filepath.Clean(target) == filepath.Clean(old) {
		return uerr("新位置与当前位置相同")
	}
	if isUnder(target, old) {
		return uerr("不能移动到它自己里面")
	}
	if !move {
		a.mu.Lock()
		ls.Path = target
		delete(a.moving, sp.FolderID)
		a.recreate[sp.FolderID] = true
		a.save()
		a.mu.Unlock()
		a.Kick()
		return nil
	}

	a.mu.Lock()
	a.moving[sp.FolderID] = "moving"
	wasPaused := ls.Paused
	ls.Paused = true // stop the engine from scanning a half moved tree
	a.save()
	a.mu.Unlock()
	a.Kick()
	go func() {
		err := a.moveSpace(sp.FolderID, old, target)
		a.mu.Lock()
		if ls := a.cfg.Spaces[sp.FolderID]; ls != nil {
			ls.Paused = wasPaused
			if err == nil {
				ls.Path = target
			}
		}
		if err != nil {
			a.moving[sp.FolderID] = err.Error()
		} else {
			delete(a.moving, sp.FolderID)
		}
		a.save()
		a.mu.Unlock()
		a.Kick()
		if err != nil {
			log.Printf("move space %s: %v", sp.Name, err)
			a.notify(a.T("更改位置失败"), a.Tf("「%s」：%v", sp.Name, err))
		} else {
			a.notify(a.T("位置已更改"), a.Tf("「%s」已移动到 %s", sp.Name, target))
		}
	}()
	return nil
}

// ClearMoveError hides a failed relocation message.
func (a *Agent) ClearMoveError(id string) {
	sp, _ := a.findSpace(id)
	if sp == nil {
		return
	}
	a.mu.Lock()
	if a.moving[sp.FolderID] != "moving" {
		delete(a.moving, sp.FolderID)
	}
	a.mu.Unlock()
}

func (a *Agent) validateTarget(p, self string, move bool) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", uerr("请选择一个文件夹")
	}
	if strings.HasPrefix(p, "~") {
		p = filepath.Join(platform.HomeDir(), p[1:])
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return "", uerr("无效的路径")
	}
	home := platform.HomeDir()
	if filepath.Clean(p) == filepath.Clean(home) || filepath.Dir(p) == p {
		return "", uerr("不能同步整个用户目录或磁盘根目录，请选择具体的项目文件夹")
	}
	if isUnder(p, a.dir) || isUnder(a.dir, p) {
		return "", uerr("不能同步 FerryNest 自身的数据目录")
	}
	if st, err := os.Stat(p); err == nil {
		if !st.IsDir() {
			return "", uerr("请选择文件夹，而不是文件")
		}
		if move {
			entries, _ := os.ReadDir(p)
			if len(entries) > 0 {
				return "", uerr("目标文件夹 %s 不是空的，请选择一个新位置", p)
			}
		}
	} else if !move {
		if err := os.MkdirAll(p, 0o755); err != nil {
			return "", uerr("无法创建文件夹：%v", err)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, ls := range a.cfg.Spaces {
		if id == self {
			continue
		}
		if isUnder(p, ls.Path) {
			return "", uerr("该文件夹已在同步空间 %s 中", ls.Path)
		}
		if isUnder(ls.Path, p) {
			return "", uerr("该文件夹包含了已同步的文件夹 %s，请选择其它文件夹", ls.Path)
		}
	}
	return p, nil
}

// moveSpace waits until the engine paused the folder, then moves it.
func (a *Agent) moveSpace(folderID, src, dst string) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		if st := a.client(); st != nil {
			ctx, cancel := context.WithTimeout(a.rootCtx, 5*time.Second)
			folders, err := st.Folders(ctx)
			cancel()
			if err == nil {
				for _, f := range folders {
					if fmt.Sprint(f["id"]) == folderID && f["paused"] == true {
						return moveDir(src, dst)
					}
				}
			}
		}
		if time.Now().After(deadline) {
			return errors.New(a.T("同步引擎没有响应，请稍后重试"))
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// moveDir moves a directory, falling back to copy+delete across volumes.
func moveDir(src, dst string) error {
	if entries, err := os.ReadDir(dst); err == nil && len(entries) == 0 {
		_ = os.Remove(dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyTree(src, dst); err != nil {
		_ = os.RemoveAll(dst)
		return err
	}
	return os.RemoveAll(src)
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		default:
			if err := copyFile(p, target, info.Mode().Perm()); err != nil {
				return err
			}
			return os.Chtimes(target, info.ModTime(), info.ModTime())
		}
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
