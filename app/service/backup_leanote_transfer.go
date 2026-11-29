package service

import (
	"encoding/base64"
	"encoding/json"
	"io/ioutil"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/leanote/leanote/app/db"
	"github.com/leanote/leanote/app/info"
	. "github.com/leanote/leanote/app/lea"
	"github.com/revel/revel"
	"gopkg.in/mgo.v2/bson"
)

// 与移动端 / 桌面端互通的 .leanote 单文件格式
// { exportDate, app, apiVersion:"0.1", notes:[ {title,content,tags,isMarkdown,createdTime,updatedTime,files:[{fileId,base64,md5,type,title,isAttach,createdTime}]} ] }
// 正文中图片引用统一改写为 leanote://file/getImage?fileId=<24hex>, 与移动端一致

var leanoteImageRefRe = regexp.MustCompile(`(?:https?:\/\/[^\/\s"'()<>]+)?\/?(?:api\/file\/|file\/)?(?:getImage|outputImage)\?fileId=([0-9a-zA-Z]{24})`)
var leanoteImageLocalRe = regexp.MustCompile(`leanote:\/\/file\/getImage\?fileId=([0-9a-zA-Z]{24})`)

func formatLeanoteTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now()
	}
	return t.Format("2006-01-02 15:04:05")
}

func parseLeanoteTime(s string) time.Time {
	if s == "" {
		return time.Now()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if t, err := time.Parse("2006-01-02 15:04:05", s); err == nil {
		return t
	}
	return time.Now()
}

type leanoteFile struct {
	FileId      string `json:"fileId"`
	Base64      string `json:"base64"`
	Md5         string `json:"md5"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	IsAttach    bool   `json:"isAttach"`
	CreatedTime string `json:"createdTime"`
}

type leanoteNote struct {
	Title       string        `json:"title"`
	Content     string        `json:"content"`
	Tags        []string      `json:"tags"`
	IsMarkdown  bool          `json:"isMarkdown"`
	CreatedTime string        `json:"createdTime"`
	UpdatedTime string        `json:"updatedTime"`
	Files       []leanoteFile `json:"files"`
}

type leanoteDoc struct {
	ExportDate string        `json:"exportDate"`
	App        string        `json:"app"`
	ApiVersion string        `json:"apiVersion"`
	Notes      []leanoteNote `json:"notes"`
}

// 导出全部笔记为单个 .leanote 文件, 返回临时文件路径
func (this *BackupService) ExportLeanote(userId string, job *Job) (string, error) {
	uid := bson.ObjectIdHex(userId)
	jobUpdate(job, StageNotebooks, "正在收集笔记...", -1, -1)

	notes := []info.Note{}
	db.Notes.Find(bson.M{"UserId": uid, "IsDeleted": false}).Sort("CreatedTime").All(&notes)
	noteIds := make([]bson.ObjectId, 0, len(notes))
	for _, n := range notes {
		noteIds = append(noteIds, n.NoteId)
	}
	contents := map[string]string{}
	if len(noteIds) > 0 {
		ncs := []info.NoteContent{}
		db.NoteContents.Find(bson.M{"_id": bson.M{"$in": noteIds}}).All(&ncs)
		for _, nc := range ncs {
			contents[nc.NoteId.Hex()] = nc.Content
		}
	}

	doc := leanoteDoc{
		ExportDate: formatLeanoteTime(time.Now()),
		App:        "leanote.server",
		ApiVersion: "0.1",
		Notes:      []leanoteNote{},
	}

	total := len(notes)
	jobUpdate(job, StageNotes, "正在导出笔记", 0, total)
	for i, n := range notes {
		content := contents[n.NoteId.Hex()]
		// 收集正文中引用的图片
		seen := map[string]bool{}
		var fileIds []string
		for _, m := range leanoteImageRefRe.FindAllStringSubmatch(content, -1) {
			id := m[1]
			if !seen[id] {
				seen[id] = true
				fileIds = append(fileIds, id)
			}
		}
		// 统一改写为 leanote:// 协议
		content = leanoteImageRefRe.ReplaceAllString(content, "leanote://file/getImage?fileId=$1")

		filesOut := []leanoteFile{}
		if len(fileIds) > 0 {
			imgs := []info.File{}
			db.Files.Find(bson.M{"UserId": uid, "FileId": bson.M{"$in": toObjIds(fileIds)}}).All(&imgs)
			imgMap := map[string]info.File{}
			for _, im := range imgs {
				imgMap[im.FileId.Hex()] = im
			}
			for _, fid := range fileIds {
				im, ok := imgMap[fid]
				if !ok || im.Path == "" {
					continue
				}
				raw, err := ioutil.ReadFile(filepath.Join(revel.BasePath, filepath.FromSlash(im.Path)))
				if err != nil {
					continue
				}
				filesOut = append(filesOut, leanoteFile{
					FileId:      fid,
					Base64:      base64.StdEncoding.EncodeToString(raw),
					Md5:         "",
					Type:        im.Type,
					Title:       im.Title,
					IsAttach:    false,
					CreatedTime: formatLeanoteTime(im.CreatedTime),
				})
			}
		}

		doc.Notes = append(doc.Notes, leanoteNote{
			Title:       n.Title,
			Content:     content,
			Tags:        n.Tags,
			IsMarkdown:  n.IsMarkdown,
			CreatedTime: formatLeanoteTime(n.CreatedTime),
			UpdatedTime: formatLeanoteTime(n.UpdatedTime),
			Files:       filesOut,
		})
		jobUpdate(job, StageNotes, "正在导出笔记: "+n.Title, i+1, total)
	}

	jobUpdate(job, StageWriting, "正在写入 .leanote 文件...", 100, 100)
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	f, err := ioutil.TempFile("", "leanote-export-*.leanote")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return "", err
	}
	return f.Name(), nil
}

func toObjIds(hex []string) []bson.ObjectId {
	out := make([]bson.ObjectId, 0, len(hex))
	for _, h := range hex {
		if bson.IsObjectIdHex(h) {
			out = append(out, bson.ObjectIdHex(h))
		}
	}
	return out
}

// 从 .leanote 文件导入笔记
func (this *BackupService) ImportLeanote(userId, uploadPath string, job *Job) (*BackupImportResult, error) {
	uid := bson.ObjectIdHex(userId)
	res := &BackupImportResult{}

	data, err := ioutil.ReadFile(uploadPath)
	if err != nil {
		return nil, err
	}
	var doc leanoteDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Notes) == 0 {
		return res, nil
	}

	// 目标笔记本: 新建一个 "Leanote 导入"
	jobUpdate(job, StageNotebooks, "正在创建笔记本...", -1, -1)
	nb := info.Notebook{UserId: uid, Title: "Leanote 导入", Seq: 0}
	ok, newNb := notebookService.AddNotebook(nb)
	var notebookId bson.ObjectId
	if ok {
		notebookId = newNb.NotebookId
		res.Notebooks++
	}
	if err := os.MkdirAll(filepath.Join(revel.BasePath, "files"), 0755); err != nil {
		return nil, err
	}

	total := len(doc.Notes)
	jobUpdate(job, StageNotes, "正在导入笔记", 0, total)
	for i, lnote := range doc.Notes {
		// 1. 先落盘图片, 建立旧 fileId -> 新 fileId
		idMap := map[string]string{}
		for _, lf := range lnote.Files {
			if lf.IsAttach || lf.Base64 == "" {
				continue // 与移动端一致, 只处理图片
			}
			raw, derr := base64.StdEncoding.DecodeString(lf.Base64)
			if derr != nil || len(raw) == 0 {
				continue
			}
			newId := bson.NewObjectId()
			ext := ""
			if lf.Type != "" {
				ext = "." + strings.ToLower(strings.SplitN(lf.Type, "/", 2)[0])
				// 取常见扩展名
				switch lf.Type {
				case "image/jpeg", "image/jpg":
					ext = ".jpg"
				case "image/png":
					ext = ".png"
				case "image/gif":
					ext = ".gif"
				case "image/webp":
					ext = ".webp"
				case "image/bmp":
					ext = ".bmp"
				}
			}
			if ext == "" {
				ext = ".png"
			}
			dir := "files/" + GetRandomFilePath(userId, newId.Hex()) + "/images"
			absDir := filepath.Join(revel.BasePath, filepath.FromSlash(dir))
			if merr := os.MkdirAll(absDir, 0755); merr != nil {
				continue
			}
			name := newId.Hex() + ext
			abs := filepath.Join(absDir, name)
			if werr := ioutil.WriteFile(abs, raw, 0644); werr != nil {
				continue
			}
			img := info.File{
				FileId:         newId,
				UserId:         uid,
				AlbumId:        bson.ObjectIdHex(DEFAULT_ALBUM_ID),
				Name:           name,
				Title:          lf.Title,
				Size:           GetFilesize(abs),
				Type:           lf.Type,
				Path:           dir + "/" + name,
				IsDefaultAlbum: true,
				CreatedTime:    parseLeanoteTime(lf.CreatedTime),
			}
			if img.CreatedTime.IsZero() {
				img.CreatedTime = time.Now()
			}
			if ok2, _ := fileService.AddImage(img, "", userId, false); ok2 {
				idMap[lf.FileId] = newId.Hex()
				res.Images++
			}
		}

		// 2. 改写正文中 leanote:// 引用为服务端图片地址
		content := lnote.Content
		if len(idMap) > 0 {
			content = leanoteImageLocalRe.ReplaceAllStringFunc(content, func(match string) string {
				sub := leanoteImageLocalRe.FindStringSubmatch(match)
				if len(sub) > 1 {
					if newId, ok := idMap[sub[1]]; ok {
						return "/api/file/getImage?fileId=" + newId
					}
				}
				return match
			})
		}

		// 3. 新建笔记
		created := parseLeanoteTime(lnote.CreatedTime)
		updated := parseLeanoteTime(lnote.UpdatedTime)
		note := info.Note{
			UserId:      uid,
			NotebookId:  notebookId,
			Title:       lnote.Title,
			Tags:        lnote.Tags,
			IsMarkdown:  lnote.IsMarkdown,
			CreatedTime: created,
			UpdatedTime: updated,
		}
		noteContent := info.NoteContent{
			UserId:      uid,
			Content:     content,
			CreatedTime: created,
			UpdatedTime: updated,
		}
		newNote := noteService.AddNoteAndContent(note, noteContent, uid)
		if newNote.NoteId != "" {
			res.Notes++
		}
		jobUpdate(job, StageNotes, "正在导入笔记: "+lnote.Title, i+1, total)
	}
	return res, nil
}
