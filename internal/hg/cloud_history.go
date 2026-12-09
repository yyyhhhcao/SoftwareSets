package hg

import (
	"context"
	"slices"
)

// ReadCloudHistory pages through the account's history of series, then of
// single videos; the newest row of a series wins. Single videos are extra:
// when they fail to load, the series still count.
func ReadCloudHistory(ctx context.Context, api interface {
	CloudHistory(ctx context.Context, bookType, offset, limit int) (CloudHistoryPage, error)
}) ([]CloudProgress, error) {
	const (
		pageSize   = 100
		historyCap = 2000
	)
	var out []CloudProgress
	at := map[string]int{}
	for _, bookType := range []int{BookTypeSeries, BookTypeSingle} {
		read := 0
		for offset := 0; read < historyCap; {
			page, err := api.CloudHistory(ctx, bookType, offset, pageSize)
			if err != nil {
				if bookType == BookTypeSeries && read == 0 {
					return nil, err
				}
				break
			}
			read += len(page.Items)
			for _, p := range page.Items {
				if i, ok := at[p.Series.ID]; !ok {
					at[p.Series.ID] = len(out)
					out = append(out, p)
				} else if p.UpdatedAt.After(out[i].UpdatedAt) {
					out[i] = p
				}
			}
			if !page.HasMore || page.NextOffset <= offset {
				break
			}
			offset = page.NextOffset
		}
	}
	slices.SortStableFunc(out, func(x, y CloudProgress) int { return y.UpdatedAt.Compare(x.UpdatedAt) })
	return out, nil
}
