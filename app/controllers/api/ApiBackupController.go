package api

import (
	"fmt"
	"io/ioutil"
	"os"
	"time"

	"github.com/leanote/leanote/app/service"
	"github.com/revel/revel"
	"gopkg.in/mgo.v2/bson"
)

// 全量备份/恢复 API (网页版/桌面版/Android 共用)
type ApiBackup struct {
	ApiBaseContrller
}

func backupRe(ok bool, msg string, item interface{}) map[string]interface{} {
	re := map[string]interface{}{"Ok": ok, "Msg": msg}
	if item != nil {
		re["Item"] = item
	}
	return re
}

// 一键导出全部笔记/图片/附件/笔记本结构
// GET /api/backup/export
func (c ApiBackup) Export() revel.Result {
	userId := c.getUserId()
	if userId == "" || !bson.IsObjectIdHex(userId) {
		return c.RenderJSON(backupRe(false, "notLogin", nil))
	}
	p, err := backupService.ExportZip(userId)
	if err != nil {
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	f, err := os.Open(p)
	if err != nil {
		os.Remove(p)
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	name := "leanote-backup-" + time.Now().Format("20060102-150405") + ".zip"
	// 文件在响应结束后删除
	go func() {
		time.Sleep(10 * time.Minute)
		os.Remove(p)
	}()
	return c.RenderBinary(f, name, revel.Attachment, time.Now())
}

// 一键恢复全部数据
// POST /api/backup/import  (multipart: file)
func (c ApiBackup) Import() revel.Result {
	userId := c.getUserId()
	if userId == "" || !bson.IsObjectIdHex(userId) {
		return c.RenderJSON(backupRe(false, "notLogin", nil))
	}
	files := c.Params.Files["file"]
	if len(files) == 0 {
		return c.RenderJSON(backupRe(false, "noFile", nil))
	}
	src, err := files[0].Open()
	if err != nil {
		return c.RenderJSON(backupRe(false, "noFile", nil))
	}
	defer src.Close()
	tmp, err := ioutil.TempFile("", "leanote-upload-*.zip")
	if err != nil {
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err = tmp.ReadFrom(src); err != nil {
		tmp.Close()
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	tmp.Close()

	res, err := backupService.ImportZip(userId, tmpPath)
	if err != nil {
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	return c.RenderJSON(backupRe(true, "ok", res))
}

// 管理员: 导出 mongo 整库(备份)
// POST /api/backup/mongoExport
func (c ApiBackup) MongoExport() revel.Result {
	if !c.isAdmin() {
		return c.RenderJSON(backupRe(false, "noPerm", nil))
	}
	p, err := backupService.MongoExportZip()
	if err != nil {
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	f, err := os.Open(p)
	if err != nil {
		os.Remove(p)
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	go func() {
		time.Sleep(10 * time.Minute)
		os.Remove(p)
	}()
	name := "leanote-mongo-" + time.Now().Format("20060102-150405") + ".zip"
	return c.RenderBinary(f, name, revel.Attachment, time.Now())
}

// 管理员: 从 mongo 备份恢复
// POST /api/backup/mongoImport (multipart: file)
func (c ApiBackup) MongoImport() revel.Result {
	if !c.isAdmin() {
		return c.RenderJSON(backupRe(false, "noPerm", nil))
	}
	files := c.Params.Files["file"]
	if len(files) == 0 {
		return c.RenderJSON(backupRe(false, "noFile", nil))
	}
	src, err := files[0].Open()
	if err != nil {
		return c.RenderJSON(backupRe(false, "noFile", nil))
	}
	defer src.Close()
	tmp, err := ioutil.TempFile("", "leanote-mongo-upload-*.zip")
	if err != nil {
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err = tmp.ReadFrom(src); err != nil {
		tmp.Close()
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	tmp.Close()
	if err := backupService.MongoImportZip(tmpPath); err != nil {
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	return c.RenderJSON(backupRe(true, "ok", nil))
}

// ---------- 异步任务: 详细进度 (网页版轮询) ----------

// 将上传的文件保存到临时路径
func (c ApiBackup) saveUpload() (string, revel.Result) {
	files := c.Params.Files["file"]
	if len(files) == 0 {
		return "", c.RenderJSON(backupRe(false, "noFile", nil))
	}
	src, err := files[0].Open()
	if err != nil {
		return "", c.RenderJSON(backupRe(false, "noFile", nil))
	}
	defer src.Close()
	tmp, err := ioutil.TempFile("", "leanote-upload-*")
	if err != nil {
		return "", c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	tmpPath := tmp.Name()
	if _, err = tmp.ReadFrom(src); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return "", c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	tmp.Close()
	return tmpPath, nil
}

// 加载属于当前用户的任务
func (c ApiBackup) loadJob() (*service.Job, revel.Result) {
	id := c.Params.Query.Get("jobId")
	job := service.GetJob(id)
	if job == nil {
		return nil, c.RenderJSON(backupRe(false, "jobNotFound", nil))
	}
	if job.UserId != c.getUserId() {
		return nil, c.RenderJSON(backupRe(false, "noPerm", nil))
	}
	return job, nil
}

// GET/POST /api/backup/exportStart  异步导出完整备份包
func (c ApiBackup) ExportStart() revel.Result {
	userId := c.getUserId()
	if userId == "" || !bson.IsObjectIdHex(userId) {
		return c.RenderJSON(backupRe(false, "notLogin", nil))
	}
	job := service.NewJob(userId, "backup-export")
	go func() {
		defer func() {
			if r := recover(); r != nil {
				job.MarkError(fmt.Errorf("panic: %v", r))
			}
		}()
		p, err := backupService.ExportZipWithJob(userId, job)
		if err != nil {
			if p != "" {
				os.Remove(p)
			}
			job.MarkError(err)
			return
		}
		name := "leanote-backup-" + time.Now().Format("20060102-150405") + ".zip"
		job.MarkDone(p, name, nil)
		service.ScheduleCleanup(job, 10*time.Minute)
	}()
	return c.RenderJSON(backupRe(true, "ok", map[string]string{"jobId": job.Id}))
}

// POST /api/backup/importStart  异步从 zip 恢复
func (c ApiBackup) ImportStart() revel.Result {
	userId := c.getUserId()
	if userId == "" || !bson.IsObjectIdHex(userId) {
		return c.RenderJSON(backupRe(false, "notLogin", nil))
	}
	tmpPath, rj := c.saveUpload()
	if rj != nil {
		return rj
	}
	job := service.NewJob(userId, "backup-import")
	go func() {
		defer os.Remove(tmpPath)
		defer func() {
			if r := recover(); r != nil {
				job.MarkError(fmt.Errorf("panic: %v", r))
			}
		}()
		res, err := backupService.ImportZipWithJob(userId, tmpPath, job)
		if err != nil {
			job.MarkError(err)
			return
		}
		job.MarkDone("", "", res)
	}()
	return c.RenderJSON(backupRe(true, "ok", map[string]string{"jobId": job.Id}))
}

// GET/POST /api/backup/exportLeanoteStart  导出单个 .leanote (与移动端互通)
func (c ApiBackup) ExportLeanoteStart() revel.Result {
	userId := c.getUserId()
	if userId == "" || !bson.IsObjectIdHex(userId) {
		return c.RenderJSON(backupRe(false, "notLogin", nil))
	}
	job := service.NewJob(userId, "leanote-export")
	go func() {
		defer func() {
			if r := recover(); r != nil {
				job.MarkError(fmt.Errorf("panic: %v", r))
			}
		}()
		p, err := backupService.ExportLeanote(userId, job)
		if err != nil {
			if p != "" {
				os.Remove(p)
			}
			job.MarkError(err)
			return
		}
		name := "leanote-notes-" + time.Now().Format("20060102-150405") + ".leanote"
		job.MarkDone(p, name, nil)
		service.ScheduleCleanup(job, 10*time.Minute)
	}()
	return c.RenderJSON(backupRe(true, "ok", map[string]string{"jobId": job.Id}))
}

// POST /api/backup/importLeanoteStart  从 .leanote 导入
func (c ApiBackup) ImportLeanoteStart() revel.Result {
	userId := c.getUserId()
	if userId == "" || !bson.IsObjectIdHex(userId) {
		return c.RenderJSON(backupRe(false, "notLogin", nil))
	}
	tmpPath, rj := c.saveUpload()
	if rj != nil {
		return rj
	}
	job := service.NewJob(userId, "leanote-import")
	go func() {
		defer os.Remove(tmpPath)
		defer func() {
			if r := recover(); r != nil {
				job.MarkError(fmt.Errorf("panic: %v", r))
			}
		}()
		res, err := backupService.ImportLeanote(userId, tmpPath, job)
		if err != nil {
			job.MarkError(err)
			return
		}
		job.MarkDone("", "", res)
	}()
	return c.RenderJSON(backupRe(true, "ok", map[string]string{"jobId": job.Id}))
}

// GET /api/backup/progress?jobId=  轮询任务进度
func (c ApiBackup) Progress() revel.Result {
	job, rj := c.loadJob()
	if rj != nil {
		return rj
	}
	return c.RenderJSON(backupRe(true, "ok", job))
}

// GET /api/backup/download?jobId=  下载任务生成的文件
func (c ApiBackup) Download() revel.Result {
	job, rj := c.loadJob()
	if rj != nil {
		return rj
	}
	if !job.Done || job.Stage == service.StageError || job.FilePath == "" {
		return c.RenderJSON(backupRe(false, "notReady", nil))
	}
	f, err := os.Open(job.FilePath)
	if err != nil {
		return c.RenderJSON(backupRe(false, err.Error(), nil))
	}
	// 下载完成后清理文件与任务记录
	service.ScheduleCleanup(job, 60*time.Second)
	return c.RenderBinary(f, job.FileName, revel.Attachment, time.Now())
}

func (c ApiBackup) isAdmin() bool {
	u := userService.GetUserInfo(c.getUserId())
	return u.Username == leanoteUserId
}
