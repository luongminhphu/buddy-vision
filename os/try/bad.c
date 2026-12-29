#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <errno.h>
#include <fcntl.h>
#include <sys/mman.h>
#define KERNEL ((void*)0xffffff8040200000ul)
int main(int c,char**v){int t=atoi(v[1]);char*p;setvbuf(stdout,0,_IONBF,0);
 switch(t){
 case 1:*(volatile int*)0=1;break;
 case 2:*(volatile int*)KERNEL=1;break;
 case 3:printf("write from kernel: %zd %d\n",write(1,KERNEL,64),errno);printf("read into kernel: %zd %d\n",read(0,KERNEL,64),errno);
        printf("across the edge: %zd %d\n",write(1,(void*)0x7ffffff000,8192),errno);printf("wrap: %zd %d\n",write(open("/dev/null",1),main,-1ul),errno);
        printf("path: %d %d\n",open(KERNEL,0),errno);printf("munmap kernel: %d %d\n",munmap(KERNEL,4096),errno);
        printf("fixed on kernel: %p %d\n",mmap(KERNEL,4096,3,MAP_FIXED|MAP_PRIVATE|MAP_ANONYMOUS,-1,0),errno);return 0;
 case 4:{unsigned code[]={0xd65f03c0};((void(*)(void))code)();break;}
 case 5:*(volatile int*)main=1;break;
 case 6:for(;;){p=mmap(0,1<<20,3,MAP_PRIVATE|MAP_ANONYMOUS,-1,0);if(p==MAP_FAILED){printf("mmap said no\n");return 1;}memset(p,1,1<<20);}
 case 7:printf("wx: %p %d\n",mmap(0,4096,7,MAP_PRIVATE|MAP_ANONYMOUS,-1,0),errno);asm volatile("msr daifset,#15");break;
 case 8:asm volatile("mrs x0,ttbr1_el1":::"x0");break;
 case 9:{volatile char b[64];for(volatile char*q=b;;q-=4096)*q=1;}
 case 10:{/* random mmap, munmap, mremap, mprotect against a model kept outside */
  enum{N=200};static char*a[N];static size_t n[N];static unsigned char k[N];srand(atoi(v[2]));long ops=0;
  for(int i=0;i<60000;i++){int j=rand()%N;size_t s=(1+rand()%40)*4096ul;
   if(!a[j]){a[j]=mmap(0,s,3,MAP_PRIVATE|MAP_ANONYMOUS,-1,0);if(a[j]==MAP_FAILED)abort();n[j]=s;k[j]=rand();
     for(size_t o=0;o<s;o+=4096)if(a[j][o]||a[j][o+4095]){printf("not zero\n");return 3;}
     for(size_t o=0;o<s;o+=4096)a[j][o]=k[j],a[j][o+4095]=k[j]^o>>12;}
   else{for(size_t o=0;o<n[j];o+=4096)if((unsigned char)a[j][o]!=k[j]||(unsigned char)a[j][o+4095]!=(unsigned char)(k[j]^o>>12)){printf("lost at %d\n",i);return 4;}
     switch(rand()%3){case 0:munmap(a[j],n[j]);a[j]=0;break;
      case 1:{char*b=mremap(a[j],n[j],s,1);if(b==MAP_FAILED)abort();for(size_t o=n[j];o<s;o+=4096){if(b[o]){printf("grown not zero\n");return 5;}b[o]=k[j];b[o+4095]=k[j]^o>>12;}a[j]=b;n[j]=s;break;}
      case 2:mprotect(a[j],n[j],1);mprotect(a[j],n[j]/8192*4096+4096,3);mprotect(a[j],n[j],3);}}
   ops++;}
  for(int j=0;j<N;j++)if(a[j])munmap(a[j],n[j]);
  printf("%ld fine\n",ops);return 0;}
 case 11:{/* a file's page, and the kernel's page where signals return, are shared with every program: never writable */
  int a=mprotect((void*)((unsigned long)main&~4095ul),4096,3),b=mprotect((void*)0x7ffffff000ul,4096,3);
  printf("shared pages writable: %d %d\n",a,b);*(volatile int*)main=1;break;}
 }printf("STILL HERE\n");return 0;}
