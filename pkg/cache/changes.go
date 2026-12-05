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

package cache

import "sync"

// Changes notifies its subscribers when state that instance types are computed from changes out of band, such as an
// offering marked unavailable or a price refresh, so that the instance types core keeps as cluster state are asked for
// again. The zero value has no subscribers.
type Changes struct {
	mu          sync.RWMutex
	subscribers []func()
}

// OnChange subscribes fn to each change. fn is called on the goroutine that made the change, so it must not block.
func (c *Changes) OnChange(fn func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.subscribers = append(c.subscribers, fn)
}

// Notify calls each subscriber.
func (c *Changes) Notify() {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, fn := range c.subscribers {
		fn()
	}
}
