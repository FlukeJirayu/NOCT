// One square in a status grid. idle = not being checked or not running.
// maintenance = the last check failed, during maintenance.
export type Cell = {
	key: string;
	href?: string; // resolve()d; without it the square is not a link
	label: string; // name and state, read out and shown on hover
	state: 'up' | 'down' | 'pending' | 'unknown' | 'maintenance' | 'idle';
};
