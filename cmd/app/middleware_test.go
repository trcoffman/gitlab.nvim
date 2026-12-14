package app

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/harrisoncramer/gitlab.nvim/cmd/app/git"
	gitlab "gitlab.com/gitlab-org/api/client-go"
)

type FakePayload struct {
	Foo string `json:"foo" validate:"required"`
}

type fakeHandler struct{}

func (f fakeHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	data := SuccessResponse{Message: "Some message"}
	j, _ := json.Marshal(data)
	w.Write(j) // nolint

}

func TestMethodMiddleware(t *testing.T) {
	t.Run("Fails a bad method", func(t *testing.T) {
		request := makeRequest(t, http.MethodGet, "/foo", nil)
		mw := withMethodCheck(http.MethodPost)
		handler := middleware(fakeHandler{}, mw)
		data, status := getFailData(t, handler, request)
		assert(t, data.Message, "Invalid request type")
		assert(t, data.Error, "Expected: POST")
		assert(t, status, http.StatusMethodNotAllowed)
	})
	t.Run("Fails bad method with multiple", func(t *testing.T) {
		request := makeRequest(t, http.MethodGet, "/foo", nil)
		mw := withMethodCheck(http.MethodPost, http.MethodPatch)
		handler := middleware(fakeHandler{}, mw)
		data, status := getFailData(t, handler, request)
		assert(t, data.Message, "Invalid request type")
		assert(t, data.Error, "Expected: POST; PATCH")
		assert(t, status, http.StatusMethodNotAllowed)
	})
	t.Run("Allows ok method through", func(t *testing.T) {
		request := makeRequest(t, http.MethodGet, "/foo", nil)
		mw := withMethodCheck(http.MethodGet)
		handler := middleware(fakeHandler{}, mw)
		data := getSuccessData(t, handler, request)
		assert(t, data.Message, "Some message")
	})
}

func TestWithMrMiddleware(t *testing.T) {
	t.Run("Loads an MR ID into the projectInfo", func(t *testing.T) {
		request := makeRequest(t, http.MethodGet, "/foo", nil)
		d := data{
			projectInfo: &ProjectInfo{},
			gitInfo:     &git.GitData{BranchName: "foo"},
		}
		mw := withMr(d, fakeMergeRequestLister{})
		handler := middleware(fakeHandler{}, mw)
		getSuccessData(t, handler, request)
		if d.projectInfo.MergeId != 10 {
			t.FailNow()
		}
	})
	t.Run("Finds a chosen MR by IID alone and names a detached HEAD after its source branch", func(t *testing.T) {
		request := makeRequest(t, http.MethodGet, "/foo", nil)
		d := data{
			projectInfo: &ProjectInfo{},
			gitInfo:     &git.GitData{BranchName: "HEAD"},
		}
		pluginOptions.ChosenMrIID = 10
		defer func() { pluginOptions.ChosenMrIID = 0 }()
		lister := &recordingMergeRequestLister{}
		mw := withMr(d, lister)
		handler := middleware(fakeHandler{}, mw)
		getSuccessData(t, handler, request)
		assert(t, d.projectInfo.MergeId, int64(10))
		assert(t, d.gitInfo.BranchName, "feature")
		if lister.opts.SourceBranch != nil {
			t.Fatalf("expected no source branch filter, got %q", *lister.opts.SourceBranch)
		}
	})
	t.Run("Handles when there are no MRs", func(t *testing.T) {
		request := makeRequest(t, http.MethodGet, "/foo", nil)
		d := data{
			projectInfo: &ProjectInfo{},
			gitInfo:     &git.GitData{BranchName: "foo"},
		}
		mw := withMr(d, fakeMergeRequestLister{emptyResponse: true})
		handler := middleware(fakeHandler{}, mw)
		data, status := getFailData(t, handler, request)
		assert(t, status, http.StatusNotFound)
		assert(t, data.Message, "No MRs Found")
		assert(t, data.Error, "branch 'foo' does not have any merge requests")
	})
	t.Run("Handles when there are too many MRs", func(t *testing.T) {
		request := makeRequest(t, http.MethodGet, "/foo", nil)
		d := data{
			projectInfo: &ProjectInfo{},
			gitInfo:     &git.GitData{BranchName: "foo"},
		}
		mw := withMr(d, fakeMergeRequestLister{multipleMrs: true})
		handler := middleware(fakeHandler{}, mw)
		data, status := getFailData(t, handler, request)
		assert(t, status, http.StatusBadRequest)
		assert(t, data.Message, "Multiple MRs found")
		assert(t, data.Error, "please call gitlab.choose_merge_request()")
	})
}

func TestValidatorMiddleware(t *testing.T) {
	t.Run("Should error with missing field", func(t *testing.T) {
		request := makeRequest(t, http.MethodPost, "/foo", FakePayload{}) // No Foo field
		data, status := getFailData(t, middleware(
			fakeHandler{},
			withPayloadValidation(methodToPayload{http.MethodPost: newPayload[FakePayload]}),
		), request)
		assert(t, data.Message, "Invalid payload")
		assert(t, data.Error, "Foo is required")
		assert(t, status, http.StatusBadRequest)
	})
	t.Run("Should allow valid payload through", func(t *testing.T) {
		request := makeRequest(t, http.MethodPost, "/foo", FakePayload{Foo: "Some payload"})
		data := getSuccessData(t, middleware(
			fakeHandler{},
			withPayloadValidation(methodToPayload{http.MethodPost: newPayload[FakePayload]}),
		), request)
		assert(t, data.Message, "Some message")
	})
	t.Run("Should reject a line_range with a missing endpoint instead of panicking", func(t *testing.T) {
		payload := PostCommentRequest{
			Comment: "Some comment",
			PositionData: PositionData{
				FileName:  "file.txt",
				LineRange: &LineRange{}, // Start and End left nil
			},
		}
		request := makeRequest(t, http.MethodPost, "/mr/comment", payload)
		svc := middleware(
			commentService{testProjectData, fakeCommentClient{}},
			withMr(testProjectData, fakeMergeRequestLister{}),
			withPayloadValidation(methodToPayload{http.MethodPost: newPayload[PostCommentRequest]}),
			withMethodCheck(http.MethodPost),
		)
		data, status := getFailData(t, svc, request)
		assert(t, data.Message, "Invalid payload")
		assert(t, data.Error, "Start is required; End is required")
		assert(t, status, http.StatusBadRequest)
	})
	t.Run("Should reject a missing line_range when FileName is set", func(t *testing.T) {
		payload := PostCommentRequest{
			Comment: "Some comment",
			PositionData: PositionData{
				FileName: "file.txt",
				// LineRange left nil entirely (not just an empty struct).
			},
		}
		request := makeRequest(t, http.MethodPost, "/mr/comment", payload)
		svc := middleware(
			commentService{testProjectData, fakeCommentClient{}},
			withMr(testProjectData, fakeMergeRequestLister{}),
			withPayloadValidation(methodToPayload{http.MethodPost: newPayload[PostCommentRequest]}),
			withMethodCheck(http.MethodPost),
		)
		data, status := getFailData(t, svc, request)
		assert(t, data.Message, "Invalid payload")
		assert(t, data.Error, "The field 'LineRange' failed on validation on the 'required_with' tag")
		assert(t, status, http.StatusBadRequest)
	})
	t.Run("Should allow a missing line_range when there is no FileName (unlinked comment)", func(t *testing.T) {
		payload := PostCommentRequest{
			Comment: "Some comment",
			// PositionData is left zero-valued: no FileName, no LineRange.
		}
		request := makeRequest(t, http.MethodPost, "/mr/comment", payload)
		svc := middleware(
			commentService{testProjectData, fakeCommentClient{}},
			withMr(testProjectData, fakeMergeRequestLister{}),
			withPayloadValidation(methodToPayload{http.MethodPost: newPayload[PostCommentRequest]}),
			withMethodCheck(http.MethodPost),
		)
		data := getSuccessData(t, svc, request)
		assert(t, data.Message, "Comment created successfully")
	})
}

type recordingMergeRequestLister struct {
	opts *gitlab.ListProjectMergeRequestsOptions
}

func (f *recordingMergeRequestLister) ListProjectMergeRequests(pid interface{}, opt *gitlab.ListProjectMergeRequestsOptions, options ...gitlab.RequestOptionFunc) ([]*gitlab.BasicMergeRequest, *gitlab.Response, error) {
	f.opts = opt
	return []*gitlab.BasicMergeRequest{{IID: 10, SourceBranch: "feature"}}, &gitlab.Response{Response: &http.Response{StatusCode: http.StatusOK}}, nil
}
