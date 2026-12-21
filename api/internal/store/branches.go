package store

import "context"

type Branch struct {
	ID      int
	Name    string
	Lat     float64
	Lng     float64
	RadiusM int
	Active  bool
	Sort    int
}

// ListBranches returns branches ordered by sort, id.
func (s *Store) ListBranches(ctx context.Context, activeOnly bool) ([]Branch, error) {
	rows, err := s.q.QueryContext(ctx, `select id, name, lat, lng, radius_m, active, sort from branches
		where (not $1 or active) order by sort, id`, activeOnly)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []Branch{}
	for rows.Next() {
		var b Branch
		if err := rows.Scan(&b.ID, &b.Name, &b.Lat, &b.Lng, &b.RadiusM, &b.Active, &b.Sort); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// SaveBranch inserts (ID == 0; Sort is assigned max+1) or updates (Sort is left alone) and returns the id.
func (s *Store) SaveBranch(ctx context.Context, b Branch) (int, error) {
	var id int
	if b.ID == 0 {
		err := s.q.QueryRowContext(ctx, `insert into branches (name, lat, lng, radius_m, active, sort)
			values ($1, $2, $3, $4, $5, coalesce((select max(sort) + 1 from branches), 1)) returning id`,
			b.Name, b.Lat, b.Lng, b.RadiusM, b.Active).Scan(&id)
		return id, mapErr(err)
	}
	err := s.q.QueryRowContext(ctx, `update branches set name = $2, lat = $3, lng = $4, radius_m = $5, active = $6
		where id = $1 returning id`, b.ID, b.Name, b.Lat, b.Lng, b.RadiusM, b.Active).Scan(&id)
	return id, mapErr(err)
}
