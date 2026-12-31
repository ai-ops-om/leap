package standalone

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	"github.com/aws/aws-sdk-go-v2/service/route53/types"
)

type route53DNS struct{ client *route53.Client }

func newRoute53(c map[string]string, client *http.Client) DNS {
	creds := aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: c["access_key_id"], SecretAccessKey: c["secret_access_key"]}, nil
	})
	return &route53DNS{route53.New(route53.Options{Region: "us-east-1", HTTPClient: client, Credentials: creds, Retryer: aws.NopRetryer{}})}
}
func (p *route53DNS) Zones(ctx context.Context) ([]Zone, error) {
	out := []Zone{}
	pager := route53.NewListHostedZonesPaginator(p.client, &route53.ListHostedZonesInput{MaxItems: aws.Int32(100)})
	for page := 0; pager.HasMorePages(); page++ {
		if page >= 100 {
			return nil, dnsLimit()
		}
		resp, e := pager.NextPage(ctx)
		if e != nil {
			return nil, fmt.Errorf("Route 53 读取失败，请检查凭据、网络和区域读取权限")
		}
		for _, z := range resp.HostedZones {
			if z.Config != nil && z.Config.PrivateZone {
				continue
			}
			out = append(out, Zone{ID: strings.TrimPrefix(aws.ToString(z.Id), "/hostedzone/"), Name: strings.TrimSuffix(aws.ToString(z.Name), ".")})
		}
	}
	return out, nil
}
func (p *route53DNS) sets(ctx context.Context, z Zone) ([]types.ResourceRecordSet, error) {
	out := []types.ResourceRecordSet{}
	pager := route53.NewListResourceRecordSetsPaginator(p.client, &route53.ListResourceRecordSetsInput{HostedZoneId: aws.String(z.ID), MaxItems: aws.Int32(100)})
	for page := 0; pager.HasMorePages(); page++ {
		if page >= 100 {
			return nil, dnsLimit()
		}
		resp, e := pager.NextPage(ctx)
		if e != nil {
			return nil, fmt.Errorf("Route 53 读取失败，请检查凭据、网络和区域读取权限")
		}
		out = append(out, resp.ResourceRecordSets...)
	}
	return out, nil
}
func (p *route53DNS) Records(ctx context.Context, z Zone) ([]record, error) {
	sets, e := p.sets(ctx, z)
	if e != nil {
		return nil, e
	}
	out := []record{}
	for _, set := range sets {
		name := strings.TrimSuffix(strings.ToLower(aws.ToString(set.Name)), ".")
		if set.AliasTarget != nil {
			out = append(out, record{Name: name, Type: "CNAME"})
			continue
		}
		line := ""
		if set.SetIdentifier != nil || set.TrafficPolicyInstanceId != nil || set.HealthCheckId != nil || aws.ToBool(set.MultiValueAnswer) {
			line = "policy"
		}
		for _, value := range set.ResourceRecords {
			out = append(out, record{ID: rrsetID(name, string(set.Type)), Name: name, Type: string(set.Type), Value: aws.ToString(value.Value), TTL: int(aws.ToInt64(set.TTL)), Line: line})
		}
	}
	return out, nil
}

func routeChange(action types.ChangeAction, r record) types.Change {
	return types.Change{Action: action, ResourceRecordSet: &types.ResourceRecordSet{
		Name: aws.String(r.Name + "."), Type: types.RRType(r.Type), TTL: aws.Int64(int64(r.TTL)),
		ResourceRecords: []types.ResourceRecord{{Value: aws.String(r.Value)}},
	}}
}
func (p *route53DNS) change(ctx context.Context, z Zone, changes []types.Change) error {
	_, err := p.client.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{HostedZoneId: aws.String(z.ID), ChangeBatch: &types.ChangeBatch{Changes: changes}})
	if err != nil {
		return fmt.Errorf("Route 53 修改失败，请核对现有解析及写入权限")
	}
	return nil
}
func (p *route53DNS) Put(ctx context.Context, z Zone, r record) (record, error) {
	// An atomic delete/create checks the previous value and TTL before replacing it.
	changes := []types.Change{}
	if r.previous != nil {
		changes = append(changes, routeChange(types.ChangeActionDelete, *r.previous))
	}
	changes = append(changes, routeChange(types.ChangeActionCreate, r))
	r.ID = rrsetID(r.Name, r.Type)
	return r, p.change(ctx, z, changes)
}
func (p *route53DNS) Delete(ctx context.Context, z Zone, r record) error {
	return p.change(ctx, z, []types.Change{routeChange(types.ChangeActionDelete, r)})
}
