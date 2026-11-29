package service

import (
	"os"
	"sync"
	"time"

	"gopkg.in/mgo.v2/bson"
)

// 后台任务进度, 供网页端轮询展示详细进度
type JobStage string

const (
	StagePending   JobStage = "pending"
	StageNotebooks JobStage = "notebooks"
	StageNotes     JobStage = "notes"
	StageFiles     JobStage = "files"
	StageWriting   JobStage = "writing"
	StageDone      JobStage = "done"
	StageError     JobStage = "error"
)

// Job 是一次导出/导入任务的进度快照
type Job struct {
	Id        string      `json:"jobId"`
	UserId    string      `json:"-"`
	Type      string      `json:"type"`
	Stage     JobStage    `json:"stage"`
	StageText string      `json:"stageText"`
	Current   int         `json:"current"`
	Total     int         `json:"total"`
	Percent   int         `json:"percent"`
	Done      bool        `json:"done"`
	Error     string      `json:"error,omitempty"`
	Result    interface{} `json:"result,omitempty"`
	FilePath  string      `json:"-"`
	FileName  string      `json:"fileName,omitempty"`
	CreatedAt time.Time   `json:"createdAt"`
	UpdatedAt time.Time   `json:"updatedAt"`
	mu        sync.Mutex  `json:"-"`
}

func (j *Job) update(stage JobStage, text string, cur, total int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Stage = stage
	if text != "" {
		j.StageText = text
	}
	if cur >= 0 {
		j.Current = cur
	}
	if total >= 0 {
		j.Total = total
	}
	if j.Total > 0 {
		p := int(float64(j.Current) / float64(j.Total) * 100)
		if p > 100 {
			p = 100
		}
		j.Percent = p
	}
	j.UpdatedAt = time.Now()
}

func (j *Job) MarkDone(filePath, fileName string, result interface{}) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Stage = StageDone
	j.StageText = "完成"
	j.Done = true
	j.Percent = 100
	if j.Total == 0 {
		j.Total = j.Current
	}
	if j.Total > 0 {
		j.Current = j.Total
	}
	j.FilePath = filePath
	j.FileName = fileName
	j.Result = result
	j.UpdatedAt = time.Now()
}

func (j *Job) MarkError(err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Stage = StageError
	j.Done = true
	if err != nil {
		j.Error = err.Error()
	} else {
		j.Error = "unknown error"
	}
	j.StageText = "失败: " + j.Error
	j.UpdatedAt = time.Now()
}

var jobStore sync.Map // id -> *Job

// NewJob 创建一个可被控制器引用的任务
func NewJob(userId, typ string) *Job {
	return newJob(userId, typ)
}

func newJob(userId, typ string) *Job {
	j := &Job{
		Id:        bson.NewObjectId().Hex(),
		UserId:    userId,
		Type:      typ,
		Stage:     StagePending,
		StageText: "准备中...",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	jobStore.Store(j.Id, j)
	return j
}

// GetJob 供控制器读取进度
func GetJob(id string) *Job {
	v, ok := jobStore.Load(id)
	if !ok {
		return nil
	}
	return v.(*Job)
}

func deleteJob(id string) {
	jobStore.Delete(id)
}

// jobUpdate 仅在 job 非空时更新进度, 便于同步接口复用
func jobUpdate(j *Job, stage JobStage, text string, cur, total int) {
	if j == nil {
		return
	}
	j.update(stage, text, cur, total)
}

// 供控制器异步调用的带进度版本
func (this *BackupService) ExportZipWithJob(userId string, job *Job) (string, error) {
	return this.exportZip(userId, job)
}

func (this *BackupService) ImportZipWithJob(userId, uploadPath string, job *Job) (*BackupImportResult, error) {
	return this.importZip(userId, uploadPath, job)
}

// ScheduleCleanup 延迟清理任务生成的临时文件并移除任务记录
func ScheduleCleanup(j *Job, after time.Duration) {
	go func() {
		time.Sleep(after)
		if j != nil && j.FilePath != "" {
			os.Remove(j.FilePath)
		}
		if j != nil {
			deleteJob(j.Id)
		}
	}()
}
