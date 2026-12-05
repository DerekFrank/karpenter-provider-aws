/*
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package cloudprovider

import (
	"context"
	"sync"
	"time"

	"github.com/samber/lo"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	awscache "github.com/aws/karpenter-provider-aws/pkg/cache"
)

// instanceTypeChangesResync is how often every EC2NodeClass is emitted regardless of a change, for the state that
// changes only as time passes, such as a cached describe expiring. It matches the TTL of most of the provider's caches.
const instanceTypeChangesResync = awscache.DefaultTTL

// instanceTypeChanges is the source InstanceTypeChanges returns. It emits every EC2NodeClass, the request with an empty
// name, to each queue it's started on, on each change the instance type provider notifies and once each resync.
type instanceTypeChanges struct {
	mu sync.Mutex
	// queues are keyed by a token of each Start, since a queue needn't be comparable.
	queues map[*int]workqueue.TypedRateLimitingInterface[reconcile.Request]
}

func newInstanceTypeChanges() *instanceTypeChanges {
	return &instanceTypeChanges{queues: map[*int]workqueue.TypedRateLimitingInterface[reconcile.Request]{}}
}

// Start emits to queue until ctx is done.
func (s *instanceTypeChanges) Start(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
	token := new(int)
	s.mu.Lock()
	s.queues[token] = queue
	s.mu.Unlock()
	go func() {
		ticker := time.NewTicker(instanceTypeChangesResync)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				s.mu.Lock()
				delete(s.queues, token)
				s.mu.Unlock()
				return
			case <-ticker.C:
				queue.Add(reconcile.Request{})
			}
		}
	}()
	return nil
}

// notify emits every EC2NodeClass to each queue: a queue folds a request it already holds.
func (s *instanceTypeChanges) notify() {
	s.mu.Lock()
	queues := lo.Values(s.queues)
	s.mu.Unlock()
	for _, queue := range queues {
		queue.Add(reconcile.Request{})
	}
}
