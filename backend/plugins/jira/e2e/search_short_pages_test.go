/*
Licensed to the Apache Software Foundation (ASF) under one or more
contributor license agreements.  See the NOTICE file distributed with
this work for additional information regarding copyright ownership.
The ASF licenses this file to You under the Apache License, Version 2.0
(the "License"); you may not use this file except in compliance with
the License.  You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/apache/devlake/core/dal"
	"github.com/apache/devlake/core/plugin"
	"github.com/apache/devlake/helpers/e2ehelper"
	"github.com/apache/devlake/helpers/pluginhelper/api"
	"github.com/apache/devlake/plugins/jira/impl"
	"github.com/apache/devlake/plugins/jira/models"
	"github.com/apache/devlake/plugins/jira/tasks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Jira may return fewer issues than maxResults while more remain. The collection has to go on until a page comes
// without nextPageToken.
func TestCollectorsReadPastShortSearchPages(t *testing.T) {
	var jira impl.Jira
	dataflowTester := e2ehelper.NewDataFlowTester(t, "jira", jira)
	dataflowTester.Cfg.Set("API_REQUESTS_PER_HOUR", 360000)
	const connectionId, boardId = 1, 8

	// collectEpics asks for the epics of the board's issues
	dataflowTester.FlushTabler(&models.JiraIssue{})
	dataflowTester.FlushTabler(&models.JiraBoardIssue{})
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	require.Nil(t, dataflowTester.Dal.Create(&models.JiraIssue{
		ConnectionId: connectionId, IssueId: 100, EpicKey: "DL-1", Created: created, Updated: created,
	}))
	require.Nil(t, dataflowTester.Dal.Create(&models.JiraBoardIssue{ConnectionId: connectionId, BoardId: boardId, IssueId: 100}))

	for _, c := range []struct {
		subtask    plugin.SubTaskMeta
		rawTable   string
		maxResults string
	}{
		{tasks.CollectIssuesMeta, "_raw_" + tasks.RAW_ISSUE_TABLE, "3"},
		{tasks.CollectEpicsMeta, "_raw_" + tasks.RAW_EPIC_TABLE, "100"},
	} {
		t.Run(c.subtask.Name, func(t *testing.T) {
			beginJiraStatefulScenario(dataflowTester)
			dataflowTester.FlushRawTable(c.rawTable)
			fakeJira := &fakeJiraSearch{}
			fakeJira.setPages([]int{1, 2}, []int{3}, []int{4, 5, 6}, []int{7})
			var queries []url.Values
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Has("jql") {
					queries = append(queries, r.URL.Query())
				}
				fakeJira.ServeHTTP(w, r)
			}))
			defer httpServer.Close()

			taskData := &tasks.JiraTaskData{
				Options: &tasks.JiraOptions{ConnectionId: connectionId, BoardId: boardId, PageSize: 3, ScopeConfig: &models.JiraScopeConfig{}},
			}
			taskCtx := dataflowTester.SubtaskContext(taskData).TaskContext()
			apiClient, err := api.NewApiClient(context.Background(), httpServer.URL, nil, 0, "", taskCtx)
			require.Nil(t, err)
			taskData.ApiClient, err = api.CreateAsyncApiClient(taskCtx, apiClient, nil)
			require.Nil(t, err)
			defer taskData.ApiClient.Release()
			runJiraSubtaskPreservingState(t, dataflowTester, c.subtask, taskData)

			count, err := dataflowTester.Dal.Count(dal.From(c.rawTable))
			require.Nil(t, err)
			assert.Equal(t, int64(7), count)
			tokens := make([]string, 0, len(queries))
			for _, query := range queries {
				tokens = append(tokens, query.Get("nextPageToken"))
				assert.Equal(t, c.maxResults, query.Get("maxResults"))
			}
			assert.Equal(t, []string{"", "page-1", "page-2", "page-3"}, tokens)
		})
	}
}
