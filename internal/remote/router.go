package remote

import (
	"context"
	"errors"
)

// Router sends a call to the routes of the machine it is for. A host with no
// id is passed on as it is.
type Router struct {
	Next      Peer
	Directory Directory
}

var _ Peer = Router{}

func (r Router) Call(ctx context.Context, to Dest, from Origin, argv []string) (Reply, error) {
	var reply Reply
	err := Reach{r.Directory}.Try(ctx, to, func(h Dest) (err error) {
		reply, err = r.Next.Call(ctx, h, from, argv)
		return err
	})
	return reply, err
}

// Reach is how every command that reaches another machine goes through its
// routes, and what a route that answers as another machine means.
type Reach struct {
	Directory Directory
}

// Try runs try on the routes of to in order, on to the next only after
// ErrUnreachable, which says nothing ran. When a route answers as another
// machine (ErrOtherMachine) it reads the machine again: a name goes on with
// whatever it now means, an id with wherever its machine answers now, and
// either fails with ChangedError when that still reaches another machine.
func (r Reach) Try(ctx context.Context, to Dest, try func(Dest) error) error {
	err := r.routes(ctx, to, try)
	if !errors.Is(err, ErrOtherMachine) {
		return err
	}
	next, err := r.relearn(ctx, to)
	if err != nil {
		return err
	}
	if err := r.routes(ctx, next, try); !errors.Is(err, ErrOtherMachine) {
		return err
	}
	return &ChangedError{Name: to.Name}
}

func (r Reach) routes(ctx context.Context, to Dest, try func(Dest) error) error {
	if to.Check == CheckNone || len(to.Routes) == 0 {
		return try(to)
	}
	var last error
	for i, route := range to.Routes {
		h := to
		h.Server = route
		err := try(h)
		switch {
		case errors.Is(err, ErrUnreachable):
			last = err
			r.Directory.MarkRoute(ctx, to.ID, route, true)
		case err == nil && i > 0:
			r.Directory.MarkRoute(ctx, to.ID, route, false)
			return nil
		default:
			return err
		}
	}
	return last
}

// relearn forgets what is kept for the machine to was known as and asks
// again: by its id when it was asked for by id, else by its name, which may
// mean another machine now.
func (r Reach) relearn(ctx context.Context, to Dest) (Dest, error) {
	r.Directory.Forget(ctx, to.ID)
	if to.Asked == AskedByID {
		return r.relearnID(ctx, to)
	}
	m, found, err := r.Directory.Machine(ctx, to.Name)
	switch {
	case err != nil:
		return Dest{}, err
	case !found, m.Self:
		return Dest{}, &ChangedError{Name: to.Name}
	}
	return m.Dest()
}

// relearnID is where the machine with to's id answers now, under any label.
func (r Reach) relearnID(ctx context.Context, to Dest) (Dest, error) {
	w, err := r.Directory.Whereabouts(ctx, to.ID)
	switch {
	case err != nil:
		return Dest{}, err
	case w.Place != Found, w.Machine.Self:
		return Dest{}, &ChangedError{Name: to.Name}
	}
	return w.Machine.Dest()
}
