-- CPU and memory are headline facts on the list, next to the GPU SKU.
-- cpu_model holds the server-computed display name.
ALTER TABLE submissions
    ADD COLUMN cpu_sockets int,
    ADD COLUMN cpu_cores   int;
