package main

func Example_main() {
	main()
	// Output:
	// io.popen:	nil	os.execute:	nil	os.getenv:	nil
	// saved:	level=3
	// escape:	nil	../game-config.txt: path escapes from parent	0
	// absolute:	false
	// quitting
	// script exited with code 3
	// runaway script: [string "while true do pcall(function() while true do ..."]:1: time limit exceeded
	// long call done
}
