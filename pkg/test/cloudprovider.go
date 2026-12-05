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

package test

import (
	"context"
	"sync"

	. "github.com/onsi/ginkgo/v2" //nolint:revive,staticcheck
	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
	karpv1 "sigs.k8s.io/karpenter/pkg/apis/v1"
	corecloudprovider "sigs.k8s.io/karpenter/pkg/cloudprovider"
	coreoptions "sigs.k8s.io/karpenter/pkg/operator/options"

	v1 "github.com/aws/karpenter-provider-aws/pkg/apis/v1"
	"github.com/aws/karpenter-provider-aws/pkg/operator/options"
)

// ReportingCloudProvider is a spec's CloudProvider for the instance type feed that expectations.NewClusterState runs,
// which tells the feed what a write or a change waits for, as core's fake provider does:
//   - Reports: a write of a NodeClass through env.Client returns once the feed publishes it, unless the provider
//     reports no set for its generation. Without it, a write of an EC2NodeClass the provider computes no instance types
//     for, such as one with no subnets in its status yet, would wait for a publish that never comes.
//   - AwaitInstanceTypeChanges: a change the provider emits on InstanceTypeChanges, such as an offering marked
//     unavailable or a price refresh, returns once the feed publishes it, so a spec that changes the provider's state and
//     then provisions schedules against the change, as it did when the provisioner asked the provider itself.
//
// It also computes the instance types with the options of the spec's ctx as it is when the feed asks, rather than of
// the ctx the cluster state was built with, as the provisioner did when it asked the provider itself: a spec that
// enables a feature gate and then writes its NodeClass has the instance types computed with the gate.
type ReportingCloudProvider struct {
	corecloudprovider.CloudProvider

	ctx        func() context.Context
	kubeClient client.Client

	mu     sync.Mutex
	awaits map[*func(string) func()]struct{}
}

// NewReportingCloudProvider wraps cloudProvider for a spec, whose ctx, as ctx returns it, carries the options its
// instance types read.
func NewReportingCloudProvider(ctx func() context.Context, kubeClient client.Client, cloudProvider corecloudprovider.CloudProvider) *ReportingCloudProvider {
	return &ReportingCloudProvider{CloudProvider: cloudProvider, ctx: ctx, kubeClient: kubeClient, awaits: map[*func(string) func()]struct{}{}}
}

// Reports returns whether the provider reports a set of instance types for the EC2NodeClass named name at generation.
func (c *ReportingCloudProvider) Reports(name string, generation int64) bool {
	ctx := c.ctx()
	nodeClass := &v1.EC2NodeClass{}
	if err := c.kubeClient.Get(ctx, types.NamespacedName{Name: name}, nodeClass); err != nil || nodeClass.Generation != generation {
		return false
	}
	set, err := c.InstanceTypes(ctx, nodeClass)
	return err == nil && set.ObservedGeneration == generation
}

// InstanceTypes is the provider's, computed with the options of the spec's ctx.
func (c *ReportingCloudProvider) InstanceTypes(ctx context.Context, nodeClass client.Object) (corecloudprovider.InstanceTypeSet, error) {
	current := c.ctx()
	ctx = coreoptions.ToContext(ctx, coreoptions.FromContext(current))
	ctx = options.ToContext(ctx, options.FromContext(current))
	return c.CloudProvider.InstanceTypes(ctx, nodeClass)
}

// AwaitInstanceTypeChanges registers await, which each change the provider emits calls before it's emitted, and whose
// returned func the emit calls once it's emitted. It returns a func that unregisters await.
func (c *ReportingCloudProvider) AwaitInstanceTypeChanges(await func(name string) func()) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.awaits[&await] = struct{}{}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.awaits, &await)
	}
}

// InstanceTypeChanges is the provider's, with each emit returning once the feed has published it.
func (c *ReportingCloudProvider) InstanceTypeChanges() source.TypedSource[reconcile.Request] {
	changes := c.CloudProvider.InstanceTypeChanges()
	return source.Func(func(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
		return changes.Start(ctx, awaitingQueue{TypedRateLimitingInterface: queue, provider: c})
	})
}

// awaitingQueue is the feed's queue, whose Add of a provider's change returns once the feed has published it.
type awaitingQueue struct {
	workqueue.TypedRateLimitingInterface[reconcile.Request]
	provider *ReportingCloudProvider
}

func (q awaitingQueue) Add(r reconcile.Request) {
	q.provider.mu.Lock()
	waits := lo.MapToSlice(q.provider.awaits, func(await *func(string) func(), _ struct{}) func() { return (*await)(r.Name) })
	q.provider.mu.Unlock()
	q.TypedRateLimitingInterface.Add(r)
	for _, wait := range waits {
		// A change may be emitted from a goroutine of the provider's, such as a cache's janitor, whose failure to see
		// it published fails the spec rather than the process.
		func() {
			defer GinkgoRecover()
			wait()
		}()
	}
}

// InstanceTypes returns the instance types the provider reports for the NodePool's EC2NodeClass, as the provider's
// GetInstanceTypes did before instance types became cluster state: none if the EC2NodeClass doesn't exist.
func InstanceTypes(ctx context.Context, kubeClient client.Client, cloudProvider corecloudprovider.CloudProvider, nodePool *karpv1.NodePool) ([]*corecloudprovider.InstanceType, error) {
	nodeClass := &v1.EC2NodeClass{}
	if err := kubeClient.Get(ctx, types.NamespacedName{Name: nodePool.Spec.Template.Spec.NodeClassRef.Name}, nodeClass); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	set, err := cloudProvider.InstanceTypes(ctx, nodeClass)
	if err != nil {
		return nil, err
	}
	return set.Items, nil
}
